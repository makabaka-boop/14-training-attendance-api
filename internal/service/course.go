package service

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/benzhi/training-attendance/internal/model"
)

// scanner is satisfied by both *sql.Row and *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

// Column lists shared across get/list scans.
const (
	courseCols  = "id,title,category_id,description,instructor_id,capacity,start_date,end_date,status,created_at,updated_at,deleted_at"
	sessionCols = "id,course_id,instructor_id,title,start_time,end_time,location,status,created_at,updated_at"
	enrollCols  = "id,student_id,course_id,status,operator,enrolled_at,cancelled_at,created_at,updated_at"
	attCols     = "id,session_id,student_id,status,check_in_time,reason,operator,created_at,updated_at"
	auditCols   = "id,action,entity_type,entity_id,operator,detail,created_at"
)

func scanCourse(s scanner) (*model.Course, error) {
	c := &model.Course{}
	err := s.Scan(&c.ID, &c.Title, &c.CategoryID, &c.Description, &c.InstructorID, &c.Capacity,
		&c.StartDate, &c.EndDate, &c.Status, &c.CreatedAt, &c.UpdatedAt, &c.DeletedAt)
	return c, err
}

func scanEnrollment(s scanner) (*model.Enrollment, error) {
	e := &model.Enrollment{}
	err := s.Scan(&e.ID, &e.StudentID, &e.CourseID, &e.Status, &e.Operator, &e.EnrolledAt, &e.CancelledAt, &e.CreatedAt, &e.UpdatedAt)
	return e, err
}

func scanAttendance(s scanner) (*model.Attendance, error) {
	a := &model.Attendance{}
	err := s.Scan(&a.ID, &a.SessionID, &a.StudentID, &a.Status, &a.CheckInTime, &a.Reason, &a.Operator, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

// listPage runs the count + paginated select for a list endpoint, scanning each
// row with scan. orderBy is appended after WHERE.
func listPage[T any](db *sql.DB, table, cols, where, orderBy string, args []any, page, size int, scan func(scanner) (*T, error)) (*model.Page[*T], error) {
	var total int64
	if err := db.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE "+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	args = append(args, size, (page-1)*size)
	rows, err := db.Query("SELECT "+cols+" FROM "+table+" WHERE "+where+" "+orderBy+" LIMIT ? OFFSET ?", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []*T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, v)
	}
	return &model.Page[*T]{Items: items, Total: total, Page: page, Size: size}, nil
}

// CreateCourse validates title, capacity (1-200), dates, instructor enabled.
func (svc *Service) CreateCourse(c *model.Course) error {
	if errs := validateCourse(c); len(errs) > 0 {
		return fieldErr(errs)
	}
	in, err := svc.GetInstructor(c.InstructorID)
	if err != nil {
		return fieldErr(map[string]string{"instructor_id": "讲师不存在"})
	}
	if !in.Enabled {
		return ErrInstructorOff
	}
	if c.Status == "" {
		c.Status = model.CourseStatusPlanned
	}
	t := now()
	c.CreatedAt, c.UpdatedAt = t, t
	res, err := svc.s.DB.Exec(
		`INSERT INTO courses(title,category_id,description,instructor_id,capacity,start_date,end_date,status,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?)`,
		strings.TrimSpace(c.Title), c.CategoryID, c.Description, c.InstructorID, c.Capacity,
		c.StartDate, c.EndDate, c.Status, t, t)
	if err != nil {
		return err
	}
	c.ID, _ = res.LastInsertId()
	return nil
}

func validateCourse(c *model.Course) map[string]string {
	errs := map[string]string{}
	if strings.TrimSpace(c.Title) == "" {
		errs["title"] = "标题必填"
	}
	if c.Capacity < 1 || c.Capacity > 200 {
		errs["capacity"] = "人数上限需在1至200之间"
	}
	if !validDate(c.StartDate) || !validDate(c.EndDate) {
		errs["start_date"] = "日期格式应为 YYYY-MM-DD"
	} else if c.StartDate > c.EndDate {
		errs["end_date"] = "开始日期不得晚于结束日期"
	}
	if c.InstructorID <= 0 {
		errs["instructor_id"] = "讲师必填"
	}
	return errs
}

// GetCourse returns a non-deleted course by id.
func (svc *Service) GetCourse(id int64) (*model.Course, error) {
	c, err := scanCourse(svc.s.DB.QueryRow(
		`SELECT `+courseCols+` FROM courses WHERE id=? AND deleted_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

// UpdateCourse modifies a course, re-checking the validation rules. When the
// capacity increases and frees seats, active waitlist entries are auto-promoted
// in queue order (up to the new capacity) inside the same transaction, writing
// the enrollment, waitlist status, notification and audit log. Auto-promotion
// is skipped when the course is archived or its first session has already
// started. A capacity shrink below the current active enrollment count is
// rejected. All guards are re-read inside the transaction so concurrent callers
// cannot race the decision.
func (svc *Service) UpdateCourse(c *model.Course, operator string) error {
	if errs := validateCourse(c); len(errs) > 0 {
		return fieldErr(errs)
	}
	if c.Status == "" {
		c.Status = model.CourseStatusPlanned
	}
	t := now()
	return svc.s.InTx(func(tx *sql.Tx) error {
		// Re-read the live course state inside the tx.
		var curCap int
		var curStatus string
		if err := tx.QueryRow(
			`SELECT capacity, status FROM courses WHERE id=? AND deleted_at IS NULL`, c.ID,
		).Scan(&curCap, &curStatus); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		// Live active enrollment count.
		var active int
		if err := tx.QueryRow(
			`SELECT COUNT(*) FROM enrollments WHERE course_id=? AND status='enrolled'`, c.ID,
		).Scan(&active); err != nil {
			return err
		}
		// A shrink must not drop capacity below the active enrollment count.
		if c.Capacity < active {
			return ErrCapacityTooSmall
		}
		// Apply the course update.
		res, err := tx.Exec(
			`UPDATE courses SET title=?,category_id=?,description=?,instructor_id=?,capacity=?,start_date=?,end_date=?,status=?,updated_at=?
			 WHERE id=? AND deleted_at IS NULL`,
			strings.TrimSpace(c.Title), c.CategoryID, c.Description, c.InstructorID, c.Capacity,
			c.StartDate, c.EndDate, c.Status, t, c.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		// Auto-promote only on a capacity increase, and only when allowed
		// (course not archived, first session not started).
		if c.Capacity <= curCap {
			return nil
		}
		if c.Status == model.CourseStatusArchived || curStatus == model.CourseStatusArchived {
			return nil
		}
		started, err := firstSessionStarted(tx, c.ID)
		if err != nil {
			return err
		}
		if started {
			return nil
		}
		// Drain the waiting queue up to the new capacity.
		for active < c.Capacity {
			pid, err := svc.promoteQueueHead(tx, c.ID, operator)
			if err != nil {
				return err
			}
			if pid == 0 {
				break // queue empty
			}
			active++
		}
		return nil
	})
}

// firstSessionStarted reports whether the course's first non-cancelled session
// has already started, reading within tx for a consistent snapshot. With no
// sessions it returns false.
func firstSessionStarted(tx *sql.Tx, courseID int64) (bool, error) {
	var firstStart sql.NullString
	if err := tx.QueryRow(
		`SELECT MIN(start_time) FROM sessions WHERE course_id=? AND status!='cancelled'`, courseID).Scan(&firstStart); err != nil {
		return false, err
	}
	if firstStart.Valid {
		if ft, ok := parseFirstStart(firstStart.String); ok && !now().Before(ft) {
			return true, nil
		}
	}
	return false, nil
}

// ArchiveCourse sets the status to archived.
func (svc *Service) ArchiveCourse(id int64) error {
	return svc.setCourseStatus(id, model.CourseStatusArchived)
}

// DeleteCourse soft-deletes a course; historical data is preserved.
func (svc *Service) DeleteCourse(id int64) error {
	t := now()
	res, err := svc.s.DB.Exec(`UPDATE courses SET status=?,deleted_at=?,updated_at=? WHERE id=? AND deleted_at IS NULL`,
		model.CourseStatusArchived, t, t, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (svc *Service) setCourseStatus(id int64, status string) error {
	res, err := svc.s.DB.Exec(`UPDATE courses SET status=?,updated_at=? WHERE id=? AND deleted_at IS NULL`, status, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// CourseFilter holds list filters: keyword, instructor, dates, status.
type CourseFilter struct {
	Keyword, StartDate, EndDate, Status string
	InstructorID                        int64
}

// ListCourses returns paginated, filtered courses.
func (svc *Service) ListCourses(f CourseFilter, page, size int) (*model.Page[*model.Course], error) {
	page, size = clampPage(page, size)
	if err := validateDateRange(f.StartDate, f.EndDate); err != nil {
		return nil, err
	}
	where, args := "deleted_at IS NULL", []any{}
	where, args = applyCourseFilter(where, args, f)
	return listPage(svc.s.DB, "courses", courseCols, where, "ORDER BY id DESC", args, page, size, scanCourse)
}

func applyCourseFilter(where string, args []any, f CourseFilter) (string, []any) {
	if kw := strings.TrimSpace(f.Keyword); kw != "" {
		where += " AND (title LIKE ? OR description LIKE ?)"
		kw = "%" + kw + "%"
		args = append(args, kw, kw)
	}
	if f.InstructorID > 0 {
		where += " AND instructor_id=?"
		args = append(args, f.InstructorID)
	}
	if f.StartDate != "" {
		where += " AND start_date>=?"
		args = append(args, f.StartDate)
	}
	if f.EndDate != "" {
		where += " AND end_date<=?"
		args = append(args, f.EndDate)
	}
	if f.Status != "" {
		where += " AND status=?"
		args = append(args, f.Status)
	}
	return where, args
}

func validDate(s string) bool {
	if len(s) != 10 {
		return false
	}
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

// parseFirstStart parses an aggregated SQLite DATETIME returned by modernc.
// Returns the parsed time and ok=true on success.
func parseFirstStart(s string) (time.Time, bool) {
	for _, layout := range []string{"2006-01-02 15:04:05 -0700 MST", time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// validateDateRange enforces "params must be complete and valid".
func validateDateRange(start, end string) error {
	if start == "" && end == "" {
		return nil
	}
	if start == "" || end == "" || !validDate(start) || !validDate(end) || start > end {
		return ErrBadDateRange
	}
	return nil
}

// CreateSession generates a session. The time must fall within the course date
// range and the instructor must not have an overlapping session.
func (svc *Service) CreateSession(ss *model.Session) error {
	c, err := svc.GetCourse(ss.CourseID)
	if err != nil {
		return err
	}
	if err := validateSessionTime(ss, c.StartDate, c.EndDate); err != nil {
		return err
	}
	ss.InstructorID = c.InstructorID
	if ss.Status == "" {
		ss.Status = model.SessionStatusScheduled
	}
	overlap, err := svc.instructorOverlap(ss.InstructorID, ss.ID, ss.StartTime, ss.EndTime)
	if err != nil {
		return err
	}
	if overlap {
		return ErrOverlap
	}
	t := now()
	ss.CreatedAt, ss.UpdatedAt = t, t
	res, err := svc.s.DB.Exec(
		`INSERT INTO sessions(course_id,instructor_id,title,start_time,end_time,location,status,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		ss.CourseID, ss.InstructorID, ss.Title, ss.StartTime, ss.EndTime, ss.Location, ss.Status, t, t)
	if err != nil {
		return err
	}
	ss.ID, _ = res.LastInsertId()
	return nil
}

func validateSessionTime(ss *model.Session, courseStart, courseEnd string) error {
	if ss.EndTime.Before(ss.StartTime) || ss.StartTime.Equal(ss.EndTime) {
		return fieldErr(map[string]string{"end_time": "结束时间需晚于开始时间"})
	}
	if d := ss.StartTime.Format("2006-01-02"); d < courseStart || d > courseEnd {
		return fieldErr(map[string]string{"start_time": "上课时间需落在课程日期范围内"})
	}
	return nil
}

func (svc *Service) instructorOverlap(instructorID, excludeID int64, s, e time.Time) (bool, error) {
	q := `SELECT COUNT(*) FROM sessions WHERE instructor_id=? AND status!='cancelled' AND start_time < ? AND end_time > ?`
	args := []any{instructorID, e, s}
	if excludeID > 0 {
		q += " AND id<>?"
		args = append(args, excludeID)
	}
	var n int
	if err := svc.s.DB.QueryRow(q, args...).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// scanSession scans a session row (shared by GetSession and ListSessions).
func scanSession(s scanner) (*model.Session, error) {
	ss := &model.Session{}
	err := s.Scan(&ss.ID, &ss.CourseID, &ss.InstructorID, &ss.Title, &ss.StartTime, &ss.EndTime,
		&ss.Location, &ss.Status, &ss.CreatedAt, &ss.UpdatedAt)
	return ss, err
}

// GetSession returns a session by id.
func (svc *Service) GetSession(id int64) (*model.Session, error) {
	ss, err := scanSession(svc.s.DB.QueryRow(`SELECT `+sessionCols+` FROM sessions WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return ss, err
}

// UpdateSession modifies a session and re-checks the overlap rule.
func (svc *Service) UpdateSession(ss *model.Session) error {
	existing, err := svc.GetSession(ss.ID)
	if err != nil {
		return err
	}
	c, err := svc.GetCourse(existing.CourseID)
	if err != nil {
		return err
	}
	if err := validateSessionTime(ss, c.StartDate, c.EndDate); err != nil {
		return err
	}
	overlap, err := svc.instructorOverlap(existing.InstructorID, ss.ID, ss.StartTime, ss.EndTime)
	if err != nil {
		return err
	}
	if overlap {
		return ErrOverlap
	}
	if ss.Status == "" {
		ss.Status = existing.Status
	}
	_, err = svc.s.DB.Exec(
		`UPDATE sessions SET title=?,start_time=?,end_time=?,location=?,status=?,updated_at=? WHERE id=?`,
		ss.Title, ss.StartTime, ss.EndTime, ss.Location, ss.Status, now(), ss.ID)
	return err
}

// CompleteSession marks a session completed.
func (svc *Service) CompleteSession(id int64) error {
	res, err := svc.s.DB.Exec(`UPDATE sessions SET status=?,updated_at=? WHERE id=?`, model.SessionStatusCompleted, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SessionFilter holds list filters.
type SessionFilter struct {
	Keyword, StartDate, EndDate, Status string
	InstructorID, CourseID              int64
}

// ListSessions returns paginated, filtered sessions.
func (svc *Service) ListSessions(f SessionFilter, page, size int) (*model.Page[*model.Session], error) {
	page, size = clampPage(page, size)
	if err := validateDateRange(f.StartDate, f.EndDate); err != nil {
		return nil, err
	}
	where, args := "1=1", []any{}
	if kw := strings.TrimSpace(f.Keyword); kw != "" {
		where += " AND (title LIKE ? OR location LIKE ?)"
		args = append(args, "%"+kw+"%", "%"+kw+"%")
	}
	if f.InstructorID > 0 {
		where, args = where+" AND instructor_id=?", append(args, f.InstructorID)
	}
	if f.CourseID > 0 {
		where, args = where+" AND course_id=?", append(args, f.CourseID)
	}
	if f.StartDate != "" {
		where, args = where+" AND substr(start_time,1,10)>=?", append(args, f.StartDate)
	}
	if f.EndDate != "" {
		where, args = where+" AND substr(start_time,1,10)<=?", append(args, f.EndDate)
	}
	if f.Status != "" {
		where, args = where+" AND status=?", append(args, f.Status)
	}
	return listPage(svc.s.DB, "sessions", sessionCols, where, "ORDER BY start_time DESC, id DESC", args, page, size, scanSession)
}

// CreateEnrollment requires a valid student and a non-full course, with no
// duplicate enrollment and no active waitlist entry for the same course. The
// capacity check, waitlist check and insert run in a single transaction; a
// partial UNIQUE index on active enrollments is the database-level guarantee
// against concurrent duplicate enrollment. The waitlist auto-promotion path
// (promoteQueueHead) creates enrollments directly, bypassing these checks.
func (svc *Service) CreateEnrollment(e *model.Enrollment, operator string) error {
	st, err := svc.GetStudent(e.StudentID)
	if err != nil {
		return ErrStudentInvalid
	}
	if st.Status != model.StudentStatusActive {
		return ErrStudentInvalid
	}
	c, err := svc.GetCourse(e.CourseID)
	if err != nil {
		return ErrNotFound
	}
	if c.Status == model.CourseStatusArchived {
		return ErrCourseArchived
	}
	t := now()
	e.Status = model.EnrollmentStatusEnrolled
	e.Operator = operator
	e.EnrolledAt = t
	e.CreatedAt, e.UpdatedAt = t, t
	return svc.s.InTx(func(tx *sql.Tx) error {
		// No active enrollment for this student+course.
		var dup int
		if err := tx.QueryRow(
			`SELECT COUNT(*) FROM enrollments WHERE student_id=? AND course_id=? AND status='enrolled'`,
			e.StudentID, e.CourseID).Scan(&dup); err != nil {
			return err
		}
		if dup > 0 {
			return ErrDuplicate
		}
		// No active waitlist entry: a student cannot be both waiting and enrolled.
		var waiting int
		if err := tx.QueryRow(
			`SELECT COUNT(*) FROM waitlist_entries WHERE student_id=? AND course_id=? AND status='waiting'`,
			e.StudentID, e.CourseID).Scan(&waiting); err != nil {
			return err
		}
		if waiting > 0 {
			return ErrHasWaitlist
		}
		// Re-read live capacity + status inside the tx so a concurrent archive
		// cannot slip an enrollment into an archived course. The outside read
		// is only an early fast-path; this is the authoritative check.
		var capacity int
		var status string
		if err := tx.QueryRow(
			`SELECT capacity, status FROM courses WHERE id=? AND deleted_at IS NULL`, e.CourseID).Scan(&capacity, &status); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status == model.CourseStatusArchived {
			return ErrCourseArchived
		}
		var active int
		if err := tx.QueryRow(
			`SELECT COUNT(*) FROM enrollments WHERE course_id=? AND status='enrolled'`, e.CourseID).Scan(&active); err != nil {
			return err
		}
		if active >= capacity {
			return ErrCourseFull
		}
		res, err := tx.Exec(
			`INSERT INTO enrollments(student_id,course_id,status,operator,enrolled_at,created_at,updated_at)
			 VALUES(?,?,?,?,?,?,?)`,
			e.StudentID, e.CourseID, e.Status, operator, t, t, t)
		if err != nil {
			// Concurrent duplicate enrollment hits the partial UNIQUE index.
			if isUniqueViolation(err) {
				return ErrDuplicate
			}
			return err
		}
		e.ID, _ = res.LastInsertId()
		return nil
	})
}

func (svc *Service) enrolledCount(courseID int64) (int, error) {
	var n int
	err := svc.s.DB.QueryRow(`SELECT COUNT(*) FROM enrollments WHERE course_id=? AND status='enrolled'`, courseID).Scan(&n)
	return n, err
}

// GetEnrollment returns an enrollment by id.
func (svc *Service) GetEnrollment(id int64) (*model.Enrollment, error) {
	e, err := scanEnrollment(svc.s.DB.QueryRow(`SELECT `+enrollCols+` FROM enrollments WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return e, err
}

// CancelEnrollment is only permitted before the course's first session starts.
// If auto-promotion is allowed (course not archived, first session not started),
// the head of the course's waitlist is promoted to a formal enrollment in the
// same transaction, and a notification + audit log are written. Concurrent
// cancellations cannot oversell or double-promote: the single writer connection
// serialises transactions, and the promotion UPDATE is guarded by status.
func (svc *Service) CancelEnrollment(id int64, operator string) error {
	e, err := svc.GetEnrollment(id)
	if err != nil {
		return err
	}
	if e.Status != model.EnrollmentStatusEnrolled {
		return ErrDuplicate
	}
	// Cancellation is only permitted before the course's first session starts.
	if err := svc.assertBeforeFirstSession(e.CourseID); err != nil {
		return err
	}
	// Auto-promotion runs only when the course is not archived (first-session
	// gate already satisfied above).
	allow, err := svc.promotionAllowed(e.CourseID)
	if err != nil {
		return err
	}
	t := now()
	var promoted int64
	err = svc.s.InTx(func(tx *sql.Tx) error {
		// Cancel the enrollment. Guard by status so a double-cancel is a no-op.
		res, err := tx.Exec(
			`UPDATE enrollments SET status=?,cancelled_at=?,operator=?,updated_at=? WHERE id=? AND status='enrolled'`,
			model.EnrollmentStatusCancelled, t, operator, t, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrDuplicate
		}
		if !allow {
			return nil
		}
		pid, err := svc.promoteQueueHead(tx, e.CourseID, operator)
		if err != nil {
			return err
		}
		promoted = pid
		return nil
	})
	if err != nil {
		return err
	}
	_ = promoted // promoted enrollment id; audit already written inside tx
	return nil
}

// ListEnrollments returns paginated enrollments filterable by student and course.
func (svc *Service) ListEnrollments(studentID, courseID int64, status string, page, size int) (*model.Page[*model.Enrollment], error) {
	page, size = clampPage(page, size)
	where, args := "1=1", []any{}
	if studentID > 0 {
		where, args = where+" AND student_id=?", append(args, studentID)
	}
	if courseID > 0 {
		where, args = where+" AND course_id=?", append(args, courseID)
	}
	if status != "" {
		where, args = where+" AND status=?", append(args, status)
	}
	return listPage(svc.s.DB, "enrollments", enrollCols, where, "ORDER BY id DESC", args, page, size, scanEnrollment)
}

// RecordAttendance checks a student in. The check-in time must not be earlier
// than one hour before the session start. Completed sessions use CorrectAttendance.
func (svc *Service) RecordAttendance(a *model.Attendance, operator string) error {
	ss, err := svc.GetSession(a.SessionID)
	if err != nil {
		return err
	}
	if err := svc.assertEnrolled(a.StudentID, ss.CourseID); err != nil {
		return err
	}
	if !validAttendanceStatus(a.Status) {
		return fieldErr(map[string]string{"status": "考勤状态无效"})
	}
	checkIn := a.CheckInTime
	if checkIn == nil {
		t := now()
		checkIn = &t
	}
	if ss.Status != model.SessionStatusCompleted && checkIn.Before(ss.StartTime.Add(-time.Hour)) {
		return ErrCheckInTooEarly
	}
	a.Operator = operator
	t := now()
	a.CreatedAt, a.UpdatedAt = t, t
	res, err := svc.s.DB.Exec(
		`INSERT INTO attendance(session_id,student_id,status,check_in_time,reason,operator,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?)`,
		a.SessionID, a.StudentID, a.Status, checkIn, a.Reason, operator, t, t)
	if err != nil {
		return ErrDuplicate // UNIQUE(session_id, student_id) violation.
	}
	a.ID, _ = res.LastInsertId()
	return nil
}

// CorrectAttendance modifies an existing record. Completed sessions require a reason.
func (svc *Service) CorrectAttendance(sessionID, studentID int64, status, reason, operator string) error {
	if !validAttendanceStatus(status) {
		return fieldErr(map[string]string{"status": "考勤状态无效"})
	}
	ss, err := svc.GetSession(sessionID)
	if err != nil {
		return err
	}
	if ss.Status == model.SessionStatusCompleted && strings.TrimSpace(reason) == "" {
		return ErrCorrectionNeed
	}
	existing, err := svc.getAttendance(sessionID, studentID)
	if err != nil {
		return err
	}
	t := now()
	res, err := svc.s.DB.Exec(
		`UPDATE attendance SET status=?,reason=?,operator=?,updated_at=? WHERE session_id=? AND student_id=?`,
		status, reason, operator, t, sessionID, studentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return svc.audit("attendance_correct", "attendance", existing.ID, operator,
		fmt.Sprintf("session=%d student=%d %s->%s reason=%q", sessionID, studentID, existing.Status, status, reason))
}

// BatchAbsent marks all un-checked-in enrolled students of a completed course's
// sessions as absent, in a single transaction, skipping existing records.
func (svc *Service) BatchAbsent(courseID int64, operator string) (int, error) {
	c, err := svc.GetCourse(courseID)
	if err != nil {
		return 0, err
	}
	if now().Format("2006-01-02") <= c.EndDate {
		return 0, ErrNotEnded
	}
	marked := 0
	err = svc.s.InTx(func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id FROM sessions WHERE course_id=? AND status!='cancelled'`, courseID)
		if err != nil {
			return err
		}
		var sessionIDs []int64
		for rows.Next() {
			var sid int64
			if err := rows.Scan(&sid); err != nil {
				rows.Close()
				return err
			}
			sessionIDs = append(sessionIDs, sid)
		}
		rows.Close()
		t := now()
		for _, sid := range sessionIDs {
			er, err := tx.Query(
				`SELECT e.student_id FROM enrollments e
				 WHERE e.course_id=? AND e.status='enrolled'
				 AND NOT EXISTS (SELECT 1 FROM attendance a WHERE a.session_id=? AND a.student_id=e.student_id)`,
				courseID, sid)
			if err != nil {
				return err
			}
			for er.Next() {
				var studentID int64
				if err := er.Scan(&studentID); err != nil {
					er.Close()
					return err
				}
				if _, err := tx.Exec(
					`INSERT INTO attendance(session_id,student_id,status,check_in_time,reason,operator,created_at,updated_at)
					 VALUES(?,?,?,?,?,?,?,?)`,
					sid, studentID, model.AttendanceStatusAbsent, nil, "课程结束批量缺席", operator, t, t); err != nil {
					return err
				}
				marked++
			}
			er.Close()
		}
		return nil
	})
	return marked, err
}

// ListAttendance returns attendance records for a session.
func (svc *Service) ListAttendance(sessionID int64) ([]*model.Attendance, error) {
	rows, err := svc.s.DB.Query(`SELECT `+attCols+` FROM attendance WHERE session_id=? ORDER BY id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*model.Attendance{}
	for rows.Next() {
		a, err := scanAttendance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

func (svc *Service) assertEnrolled(studentID, courseID int64) error {
	var n int
	if err := svc.s.DB.QueryRow(
		`SELECT COUNT(*) FROM enrollments WHERE student_id=? AND course_id=? AND status='enrolled'`,
		studentID, courseID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrStudentInvalid
	}
	return nil
}

func (svc *Service) getAttendance(sessionID, studentID int64) (*model.Attendance, error) {
	a, err := scanAttendance(svc.s.DB.QueryRow(`SELECT `+attCols+` FROM attendance WHERE session_id=? AND student_id=?`, sessionID, studentID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

func validAttendanceStatus(s string) bool {
	switch s {
	case model.AttendanceStatusNormal, model.AttendanceStatusLate, model.AttendanceStatusLeave, model.AttendanceStatusAbsent:
		return true
	}
	return false
}

func (svc *Service) audit(action, entityType string, entityID int64, operator, detail string) error {
	_, err := svc.s.DB.Exec(
		`INSERT INTO audit_logs(action,entity_type,entity_id,operator,detail,created_at) VALUES(?,?,?,?,?,?)`,
		action, entityType, entityID, operator, detail, now())
	return err
}

// ListAuditLogs returns paginated audit logs.
func scanAudit(s scanner) (*model.AuditLog, error) {
	a := &model.AuditLog{}
	err := s.Scan(&a.ID, &a.Action, &a.EntityType, &a.EntityID, &a.Operator, &a.Detail, &a.CreatedAt)
	return a, err
}

// ListAuditLogs returns paginated audit logs.
func (svc *Service) ListAuditLogs(page, size int) (*model.Page[*model.AuditLog], error) {
	page, size = clampPage(page, size)
	return listPage(svc.s.DB, "audit_logs", auditCols, "1=1", "ORDER BY id DESC", nil, page, size, scanAudit)
}
