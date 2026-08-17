package service

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/benzhi/training-attendance/internal/model"
)

// WaitlistCols is the column list shared by waitlist scans.
const waitlistCols = "id,student_id,course_id,position,status,contact,applied_at,operator,promoted_to,created_at,updated_at"

// notifyCols is the column list shared by notification scans.
const notifyCols = "id,type,student_id,course_id,channel,content,operator,created_at"

func scanWaitlist(s scanner) (*model.WaitlistEntry, error) {
	w := &model.WaitlistEntry{}
	err := s.Scan(&w.ID, &w.StudentID, &w.CourseID, &w.Position, &w.Status, &w.Contact,
		&w.AppliedAt, &w.Operator, &w.PromotedTo, &w.CreatedAt, &w.UpdatedAt)
	return w, err
}

func scanNotification(s scanner) (*model.Notification, error) {
	n := &model.Notification{}
	err := s.Scan(&n.ID, &n.Type, &n.StudentID, &n.CourseID, &n.Channel, &n.Content, &n.Operator, &n.CreatedAt)
	return n, err
}

// remainingSeats returns capacity - active enrollments for a course (>= 0).
// Remaining seats are always derived from courses.capacity and live enrollments
// rather than stored, so they can never drift out of sync.
func (svc *Service) remainingSeats(courseID int64) (int, error) {
	c, err := svc.GetCourse(courseID)
	if err != nil {
		return 0, err
	}
	enrolled, err := svc.enrolledCount(courseID)
	if err != nil {
		return 0, err
	}
	rem := c.Capacity - enrolled
	if rem < 0 {
		rem = 0
	}
	return rem, nil
}

// CourseRemainingSeats returns the derived remaining seats for a course.
func (svc *Service) CourseRemainingSeats(courseID int64) (int, error) {
	return svc.remainingSeats(courseID)
}

// JoinWaitlist adds an active student to a course's waitlist. The course must be
// full and the student must have no active enrollment and no active waitlist
// entry for it. Concurrency safety: the whole check+insert runs in a single
// transaction, and a partial UNIQUE index backs it up as a hard guarantee.
func (svc *Service) JoinWaitlist(w *model.WaitlistEntry, operator string) error {
	st, err := svc.GetStudent(w.StudentID)
	if err != nil {
		return ErrStudentInvalid
	}
	if st.Status != model.StudentStatusActive {
		return ErrStudentInvalid
	}
	c, err := svc.GetCourse(w.CourseID)
	if err != nil {
		return ErrNotFound
	}
	if c.Status == model.CourseStatusArchived {
		return ErrCourseArchived
	}
	// Contact defaults to the student's reachable info.
	contact := strings.TrimSpace(w.Contact)
	if contact == "" {
		contact = pickContact(st)
	}

	t := now()
	w.Status = model.WaitlistStatusWaiting
	w.Operator = operator
	w.AppliedAt = t
	w.CreatedAt, w.UpdatedAt = t, t

	err = svc.s.InTx(func(tx *sql.Tx) error {
		// No active enrollment for this course.
		var enrolled int
		if err := tx.QueryRow(
			`SELECT COUNT(*) FROM enrollments WHERE student_id=? AND course_id=? AND status='enrolled'`,
			w.StudentID, w.CourseID).Scan(&enrolled); err != nil {
			return err
		}
		if enrolled > 0 {
			return ErrHasEnrollment
		}
		// Re-read live capacity + status inside the tx so a concurrent archive
		// or capacity change cannot race the "course is full" decision. The
		// outside read is only an early fast-path; this is the authoritative
		// check — a stale outside capacity must not admit a waitlist entry into
		// a course that now has free seats, nor into an archived course.
		var capacity int
		var status string
		if err := tx.QueryRow(
			`SELECT capacity, status FROM courses WHERE id=? AND deleted_at IS NULL`, w.CourseID).Scan(&capacity, &status); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status == model.CourseStatusArchived {
			return ErrCourseArchived
		}
		// Only allow joining when the course is genuinely full; otherwise direct
		// enrollment should be used.
		var active int
		if err := tx.QueryRow(
			`SELECT COUNT(*) FROM enrollments WHERE course_id=? AND status='enrolled'`, w.CourseID).Scan(&active); err != nil {
			return err
		}
		if active < capacity {
			return ErrWaitlistFull
		}
		// Position = one past the current tail of the waiting queue.
		var maxPos sql.NullInt64
		if err := tx.QueryRow(
			`SELECT MAX(position) FROM waitlist_entries WHERE course_id=? AND status='waiting'`, w.CourseID).Scan(&maxPos); err != nil {
			return err
		}
		w.Position = 1
		if maxPos.Valid {
			w.Position = int(maxPos.Int64) + 1
		}
		res, err := tx.Exec(
			`INSERT INTO waitlist_entries(student_id,course_id,position,status,contact,applied_at,operator,created_at,updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?)`,
			w.StudentID, w.CourseID, w.Position, w.Status, contact, w.AppliedAt, operator, t, t)
		if err != nil {
			// Partial unique index violation => duplicate active waitlist.
			if isUniqueViolation(err) {
				return ErrDuplicate
			}
			return err
		}
		w.ID, _ = res.LastInsertId()
		w.Contact = contact
		return nil
	})
	return err
}

// LeaveWaitlist cancels the student's active waitlist entry for a course.
// Subsequent waiting entries keep their position; the queue is not compacted,
// but ordering by position among status='waiting' remains stable and correct.
func (svc *Service) LeaveWaitlist(studentID, courseID int64, operator string) error {
	t := now()
	res, err := svc.s.DB.Exec(
		`UPDATE waitlist_entries SET status=?,operator=?,updated_at=? WHERE student_id=? AND course_id=? AND status='waiting'`,
		model.WaitlistStatusCancelled, operator, t, studentID, courseID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotWaiting
	}
	return nil
}

// ListWaitlist returns paginated active waitlist entries for a course, ordered
// by position (queue order).
func (svc *Service) ListWaitlist(courseID int64, status string, page, size int) (*model.Page[*model.WaitlistEntry], error) {
	page, size = clampPage(page, size)
	if _, err := svc.GetCourse(courseID); err != nil {
		return nil, err
	}
	where, args := "course_id=?", []any{courseID}
	if status == "" {
		status = model.WaitlistStatusWaiting
	}
	where += " AND status=?"
	args = append(args, status)
	return listPage(svc.s.DB, "waitlist_entries", waitlistCols, where, "ORDER BY position ASC, id ASC", args, page, size, scanWaitlist)
}

// ReorderWaitlist reassigns positions of the waiting entries for a course to the
// given entry id order. The ids must exactly cover all currently waiting
// entries; any mismatch is rejected. Runs in a transaction so the queue is never
// observed half-reordered.
func (svc *Service) ReorderWaitlist(courseID int64, orderedIDs []int64, operator string) error {
	if len(orderedIDs) == 0 {
		return ErrReorderInvalid
	}
	seen := make(map[int64]bool, len(orderedIDs))
	for _, id := range orderedIDs {
		if id <= 0 || seen[id] {
			return ErrReorderInvalid
		}
		seen[id] = true
	}
	t := now()
	return svc.s.InTx(func(tx *sql.Tx) error {
		// Lock the waiting set: confirm ids match exactly and none are stale.
		rows, err := tx.Query(
			`SELECT id FROM waitlist_entries WHERE course_id=? AND status='waiting'`, courseID)
		if err != nil {
			return err
		}
		current := make(map[int64]bool)
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			current[id] = true
		}
		rows.Close()
		if len(current) != len(orderedIDs) {
			return ErrReorderInvalid
		}
		for _, id := range orderedIDs {
			if !current[id] {
				return ErrReorderInvalid
			}
		}
		for i, id := range orderedIDs {
			if _, err := tx.Exec(
				`UPDATE waitlist_entries SET position=?,operator=?,updated_at=? WHERE id=? AND status='waiting'`,
				i+1, operator, t, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// WaitlistStats summarises a course's waitlist and seats.
type WaitlistStats struct {
	CourseID     int64  `json:"course_id"`
	Capacity     int    `json:"capacity"`
	Enrolled     int    `json:"enrolled"`
	Remaining    int    `json:"remaining"`
	WaitingCount int    `json:"waiting_count"`
	NextInLine   *int64 `json:"next_in_line,omitempty"`
}

// WaitlistStats returns the derived seat/waitlist counts for a course.
func (svc *Service) WaitlistStats(courseID int64) (*WaitlistStats, error) {
	c, err := svc.GetCourse(courseID)
	if err != nil {
		return nil, err
	}
	enrolled, err := svc.enrolledCount(courseID)
	if err != nil {
		return nil, err
	}
	r := &WaitlistStats{CourseID: courseID, Capacity: c.Capacity, Enrolled: enrolled}
	r.Remaining = c.Capacity - enrolled
	if r.Remaining < 0 {
		r.Remaining = 0
	}
	if err := svc.s.DB.QueryRow(
		`SELECT COUNT(*) FROM waitlist_entries WHERE course_id=? AND status='waiting'`, courseID).Scan(&r.WaitingCount); err != nil {
		return nil, err
	}
	if r.WaitingCount > 0 {
		var next int64
		if err := svc.s.DB.QueryRow(
			`SELECT student_id FROM waitlist_entries WHERE course_id=? AND status='waiting' ORDER BY position ASC, id ASC LIMIT 1`,
			courseID).Scan(&next); err == nil {
			r.NextInLine = &next
		}
	}
	return r, nil
}

// ListNotifications returns paginated notifications, optionally filtered by
// student and course.
func (svc *Service) ListNotifications(studentID, courseID int64, page, size int) (*model.Page[*model.Notification], error) {
	page, size = clampPage(page, size)
	where, args := "1=1", []any{}
	if studentID > 0 {
		where, args = where+" AND student_id=?", append(args, studentID)
	}
	if courseID > 0 {
		where, args = where+" AND course_id=?", append(args, courseID)
	}
	return listPage(svc.s.DB, "notifications", notifyCols, where, "ORDER BY id DESC", args, page, size, scanNotification)
}

// promoteQueueHead promotes the front waiting entry of a course to a formal
// enrollment. It is called inside the cancel-enrollment transaction so the
// cancellation and promotion are atomic. Returns the promoted enrollment id (0
// if nothing was promoted). The caller has already verified promotion is allowed
// (course not archived, first session not started).
func (svc *Service) promoteQueueHead(tx *sql.Tx, courseID int64, operator string) (int64, error) {
	// Select the head of the waiting queue.
	var (
		headID    int64
		studentID int64
	)
	err := tx.QueryRow(
		`SELECT id, student_id FROM waitlist_entries WHERE course_id=? AND status='waiting'
		 ORDER BY position ASC, id ASC LIMIT 1`, courseID).Scan(&headID, &studentID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil // nothing to promote
	}
	if err != nil {
		return 0, err
	}
	t := now()
	// Atomically claim the head: only flip if still waiting. Under the single
	// writer connection this never races, but the guard documents the invariant.
	res, err := tx.Exec(
		`UPDATE waitlist_entries SET status=?,operator=?,updated_at=? WHERE id=? AND status='waiting'`,
		model.WaitlistStatusPromoted, operator, t, headID)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, nil // lost a concurrent race; nothing promoted
	}
	// Create the formal enrollment.
	er, err := tx.Exec(
		`INSERT INTO enrollments(student_id,course_id,status,operator,enrolled_at,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?)`,
		studentID, courseID, model.EnrollmentStatusEnrolled, operator, t, t, t)
	if err != nil {
		return 0, err
	}
	enrollID, _ := er.LastInsertId()
	// Link the waitlist entry to the enrollment it produced.
	if _, err := tx.Exec(`UPDATE waitlist_entries SET promoted_to=? WHERE id=?`, enrollID, headID); err != nil {
		return 0, err
	}
	// Record a promotion notification + audit log within the same transaction.
	if _, err := tx.Exec(
		`INSERT INTO notifications(type,student_id,course_id,channel,content,operator,created_at)
		 VALUES(?,?,?,?,?,?,?)`,
		model.NotifyTypePromotion, studentID, courseID, "system",
		fmt.Sprintf("您在课程 #%d 的候补已转正为正式报名", courseID), operator, t); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(
		`INSERT INTO audit_logs(action,entity_type,entity_id,operator,detail,created_at) VALUES(?,?,?,?,?,?)`,
		"waitlist_promote", "waitlist_entry", headID, operator,
		fmt.Sprintf("course=%d student=%d -> enrollment=%d", courseID, studentID, enrollID), t); err != nil {
		return 0, err
	}
	return enrollID, nil
}

// assertBeforeFirstSession returns ErrCancelTooLate if the course's first
// (non-cancelled) session has already started. With no sessions it always passes.
func (svc *Service) assertBeforeFirstSession(courseID int64) error {
	var firstStart sql.NullString
	if err := svc.s.DB.QueryRow(
		`SELECT MIN(start_time) FROM sessions WHERE course_id=? AND status!='cancelled'`, courseID).Scan(&firstStart); err != nil {
		return err
	}
	if firstStart.Valid {
		if ft, ok := parseFirstStart(firstStart.String); ok && !now().Before(ft) {
			return ErrCancelTooLate
		}
	}
	return nil
}

// promotionAllowed reports whether auto-promotion may run for a course: the
// course must not be archived. (The first-session gate is enforced separately
// by the cancellation rule, so by the time promotion runs cancellation was
// already allowed.)
func (svc *Service) promotionAllowed(courseID int64) (bool, error) {
	c, err := svc.GetCourse(courseID)
	if err != nil {
		return false, err
	}
	if c.Status == model.CourseStatusArchived {
		return false, nil
	}
	return true, nil
}

// pickContact returns the best reachable contact string for a student.
func pickContact(st *model.Student) string {
	if st.Phone != "" {
		return st.Phone
	}
	if st.Email != "" {
		return st.Email
	}
	return ""
}

// isUniqueViolation reports whether err is a SQLite UNIQUE constraint failure.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "UNIQUE") || strings.Contains(s, "constraint failed: UNIQUE")
}
