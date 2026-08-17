package service

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/benzhi/training-attendance/internal/model"
)

// Leave-specific sentinel errors mapped to response.Error in transport.
var (
	ErrLeaveTooLate         = errors.New("须在课次结束前提交请假申请")
	ErrLeaveRemarkRequired  = errors.New("审批已结课课次需填写补充说明")
	ErrLeaveAlreadyReviewed = errors.New("请假申请已处理")
)

// reviewIntercept, when non-nil, is invoked after ReviewLeave's pre-transaction
// validation and before its transaction begins. It is a testing seam used to
// deterministically reproduce the race between leave review and a concurrent
// session completion; it is nil in production.
var reviewIntercept func(sessionID int64)

// CreateLeave validates and inserts a leave application.
//
//   - The student must hold a valid (enrolled) registration for the session's course.
//   - The application must be submitted before the session ends.
//   - At most one pending application per (student, session) is allowed; the
//     database's partial unique index enforces this even under concurrency.
func (svc *Service) CreateLeave(la *model.LeaveApplication) error {
	if !validLeaveType(la.Type) {
		return fieldErr(map[string]string{"type": "请假类型无效"})
	}
	if strings.TrimSpace(la.Reason) == "" {
		return fieldErr(map[string]string{"reason": "请假原因必填"})
	}
	if la.SessionID <= 0 {
		return fieldErr(map[string]string{"session_id": "课次必填"})
	}
	if la.StudentID <= 0 {
		return fieldErr(map[string]string{"student_id": "学员必填"})
	}
	ss, err := svc.GetSession(la.SessionID)
	if err != nil {
		return err
	}
	la.CourseID = ss.CourseID
	// Student must be validly enrolled in the course that owns this session.
	if err := svc.assertEnrolled(la.StudentID, ss.CourseID); err != nil {
		return err
	}
	// The application must be filed before the session ends.
	if !now().Before(ss.EndTime) {
		return ErrLeaveTooLate
	}
	if la.Status == "" {
		la.Status = model.LeaveStatusPending
	}
	t := now()
	la.CreatedAt, la.UpdatedAt = t, t
	la.Operator = ""
	res, err := svc.s.DB.Exec(
		`INSERT INTO leave_applications(student_id,session_id,course_id,type,reason,attachment,status,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		la.StudentID, la.SessionID, la.CourseID, la.Type, strings.TrimSpace(la.Reason), la.Attachment, la.Status, t, t)
	if err != nil {
		// Partial unique index violation => a pending application already exists.
		if isUniqueViolation(err) {
			return ErrDuplicate
		}
		return err
	}
	la.ID, _ = res.LastInsertId()
	return nil
}

// getLeave returns a leave application by id.
func (svc *Service) getLeave(id int64) (*model.LeaveApplication, error) {
	la, err := scanLeave(svc.s.DB.QueryRow(`SELECT `+leaveCols+` FROM leave_applications WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return la, err
}

// GetLeaveApplication returns a leave application by id.
func (svc *Service) GetLeaveApplication(id int64) (*model.LeaveApplication, error) {
	return svc.getLeave(id)
}

// ReviewLeave approves, rejects or revokes a leave application. The application
// status and the resulting attendance are updated atomically in one transaction.
//
// On approval an attendance record with status 'leave' is created or updated for
// the (session, student) pair, unless an existing record was already modified via
// the correction interface (corrected=1) — such records are never overwritten.
// Reviewing an already-completed session requires a supplementary remark.
func (svc *Service) ReviewLeave(id int64, decision, remark, operator string) error {
	decision = strings.TrimSpace(decision)
	switch decision {
	case model.LeaveStatusApproved, model.LeaveStatusRejected, model.LeaveStatusRevoked:
	default:
		return fieldErr(map[string]string{"decision": "审批动作无效"})
	}
	la, err := svc.getLeave(id)
	if err != nil {
		return err
	}
	// Validate the state transition.
	if !leaveTransitionAllowed(la.Status, decision) {
		return ErrLeaveAlreadyReviewed
	}
	prevStatus := la.Status
	t := now()
	// reviewIntercept (nil in production) is a testing seam that fires after the
	// pre-transaction checks and before the review transaction begins, letting a
	// test deterministically inject a concurrent session completion and reproduce
	// the race that the in-transaction session-status check below guards against.
	if reviewIntercept != nil {
		reviewIntercept(la.SessionID)
	}
	return svc.s.InTx(func(tx *sql.Tx) error {
		// Re-read the session status *inside* the transaction. Reading it before
		// the transaction would race a concurrent CompleteSession: the session
		// could be flipped to "completed" between a pre-transaction read and this
		// update, bypassing the "completed session requires a remark" rule and
		// leaving the application, session and audit log inconsistent. Reading
		// here makes the check atomic with the status flip below.
		var sessionStatus string
		if err := tx.QueryRow(`SELECT status FROM sessions WHERE id=?`, la.SessionID).Scan(&sessionStatus); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		// Reviewing an already-completed session requires a supplementary remark.
		if sessionStatus == model.SessionStatusCompleted && strings.TrimSpace(remark) == "" {
			return ErrLeaveRemarkRequired
		}
		// Optimistic guard: only flip the row if it is still in the state we read.
		// If a concurrent review changed it first, RowsAffected==0 and we abort.
		res, err := tx.Exec(
			`UPDATE leave_applications SET status=?,remark=?,operator=?,reviewed_at=?,updated_at=? WHERE id=? AND status=?`,
			decision, remark, operator, t, t, id, prevStatus)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrLeaveAlreadyReviewed
		}
		if decision == model.LeaveStatusApproved {
			if err := upsertLeaveAttendance(tx, la.SessionID, la.StudentID, la.Reason, operator, t); err != nil {
				return err
			}
		}
		_, err = tx.Exec(
			`INSERT INTO audit_logs(action,entity_type,entity_id,operator,detail,created_at) VALUES(?,?,?,?,?,?)`,
			"leave_review", "leave_application", id, operator,
			fmt.Sprintf("leave=%d %s->%s student=%d session=%d remark=%q", id, prevStatus, decision, la.StudentID, la.SessionID, remark), t)
		return err
	})
}

// leaveTransitionAllowed reports whether moving from->to is permitted.
func leaveTransitionAllowed(from, to string) bool {
	switch to {
	case model.LeaveStatusApproved, model.LeaveStatusRejected:
		return from == model.LeaveStatusPending
	case model.LeaveStatusRevoked:
		return from == model.LeaveStatusPending || from == model.LeaveStatusApproved
	}
	return false
}

// upsertLeaveAttendance creates or updates the (session, student) attendance to
// 'leave'. Records that were corrected via the correction interface are left
// untouched so manual corrections are never silently overwritten.
func upsertLeaveAttendance(tx *sql.Tx, sessionID, studentID int64, reason, operator string, t time.Time) error {
	var existingID int64
	var corrected int
	err := tx.QueryRow(
		`SELECT id, corrected FROM attendance WHERE session_id=? AND student_id=?`,
		sessionID, studentID).Scan(&existingID, &corrected)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.Exec(
			`INSERT INTO attendance(session_id,student_id,status,check_in_time,reason,operator,corrected,created_at,updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?)`,
			sessionID, studentID, model.AttendanceStatusLeave, nil, reason, operator, 0, t, t)
		return err
	}
	if err != nil {
		return err
	}
	// Never overwrite a record that was corrected via the correction interface.
	if corrected == 1 {
		return nil
	}
	_, err = tx.Exec(
		`UPDATE attendance SET status=?,reason=?,operator=?,updated_at=? WHERE id=?`,
		model.AttendanceStatusLeave, reason, operator, t, existingID)
	return err
}

// LeaveFilter holds list filters for leave applications.
type LeaveFilter struct {
	CourseID, SessionID, StudentID int64
	Status                         string
}

// ListLeaveApplications returns paginated, filtered leave applications.
func (svc *Service) ListLeaveApplications(f LeaveFilter, page, size int) (*model.Page[*model.LeaveApplication], error) {
	page, size = clampPage(page, size)
	where, args := "1=1", []any{}
	if f.CourseID > 0 {
		where, args = where+" AND course_id=?", append(args, f.CourseID)
	}
	if f.SessionID > 0 {
		where, args = where+" AND session_id=?", append(args, f.SessionID)
	}
	if f.StudentID > 0 {
		where, args = where+" AND student_id=?", append(args, f.StudentID)
	}
	if f.Status != "" {
		where, args = where+" AND status=?", append(args, f.Status)
	}
	return listPage(svc.s.DB, "leave_applications", leaveCols, where, "ORDER BY id DESC", args, page, size, scanLeave)
}

// LeaveStatsResult summarises leave application counts.
type LeaveStatsResult struct {
	Total    int64            `json:"total"`
	Pending  int64            `json:"pending"`
	Approved int64            `json:"approved"`
	Rejected int64            `json:"rejected"`
	Revoked  int64            `json:"revoked"`
	ByType   map[string]int64 `json:"by_type"`
}

// LeaveStatistics aggregates leave application counts by status and type.
// When courseID > 0 the aggregation is scoped to that course.
func (svc *Service) LeaveStatistics(courseID int64) (*LeaveStatsResult, error) {
	r := &LeaveStatsResult{ByType: map[string]int64{}}
	where, args := "1=1", []any{}
	if courseID > 0 {
		where += " AND course_id=?"
		args = append(args, courseID)
	}
	srows, err := svc.s.DB.Query(`SELECT status, COUNT(*) FROM leave_applications WHERE `+where+` GROUP BY status`, args...)
	if err != nil {
		return nil, err
	}
	for srows.Next() {
		var st string
		var n int64
		if err := srows.Scan(&st, &n); err != nil {
			srows.Close()
			return nil, err
		}
		r.Total += n
		switch st {
		case model.LeaveStatusPending:
			r.Pending = n
		case model.LeaveStatusApproved:
			r.Approved = n
		case model.LeaveStatusRejected:
			r.Rejected = n
		case model.LeaveStatusRevoked:
			r.Revoked = n
		}
	}
	srows.Close()
	trows, err := svc.s.DB.Query(`SELECT type, COUNT(*) FROM leave_applications WHERE `+where+` GROUP BY type`, args...)
	if err != nil {
		return nil, err
	}
	defer trows.Close()
	for trows.Next() {
		var ty string
		var n int64
		if err := trows.Scan(&ty, &n); err != nil {
			return nil, err
		}
		r.ByType[ty] = n
	}
	return r, nil
}
