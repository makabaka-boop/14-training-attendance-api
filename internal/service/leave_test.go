package service

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/benzhi/training-attendance/internal/model"
)

// makeLeave builds and inserts a pending sick-leave application for a student/session.
func makeLeave(t *testing.T, svc *Service, studentID, sessionID int64) *model.LeaveApplication {
	t.Helper()
	la := &model.LeaveApplication{StudentID: studentID, SessionID: sessionID, Type: model.LeaveTypeSick, Reason: "感冒发烧", Attachment: "https://files/sick.png"}
	if err := svc.CreateLeave(la); err != nil {
		t.Fatalf("create leave: %v", err)
	}
	return la
}

// leaveFixture sets up an instructor, course, one enrolled student and one session
// whose end time is after the pinned clock so leaves are allowed.
func leaveFixture(t *testing.T, svc *Service) (courseID, sessionID, studentID, instrID int64) {
	t.Helper()
	instrID = makeInstructor(t, svc, "张老师", true)
	courseID = makeCourse(t, svc, instrID, 10, "2026-09-01", "2026-09-30")
	studentID = makeStudent(t, svc, "学员甲")
	if err := svc.CreateEnrollment(&model.Enrollment{StudentID: studentID, CourseID: courseID}, "op"); err != nil {
		t.Fatalf("enroll: %v", err)
	}
	ss := makeSession(t, svc, courseID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")
	sessionID = ss.ID
	return
}

// ----------------------------- Core flow -----------------------------

func TestCreateLeave_HappyPath(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	courseID, sessionID, studentID, _ := leaveFixture(t, svc)

	la := &model.LeaveApplication{StudentID: studentID, SessionID: sessionID, Type: model.LeaveTypePersonal, Reason: "家中有事", Attachment: "https://files/a.pdf"}
	if err := svc.CreateLeave(la); err != nil {
		t.Fatalf("create leave: %v", err)
	}
	if la.ID == 0 || la.Status != model.LeaveStatusPending || la.CourseID != courseID {
		t.Fatalf("unexpected leave: %+v", la)
	}
	got, err := svc.GetLeaveApplication(la.ID)
	if err != nil {
		t.Fatalf("get leave: %v", err)
	}
	if got.Type != model.LeaveTypePersonal || got.Attachment != "https://files/a.pdf" {
		t.Fatalf("unexpected stored leave: %+v", got)
	}
}

func TestCreateLeave_InvalidType(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	_, sessionID, studentID, _ := leaveFixture(t, svc)
	err := svc.CreateLeave(&model.LeaveApplication{StudentID: studentID, SessionID: sessionID, Type: "vacation", Reason: "x"})
	assertFieldErr(t, err, "请假类型无效")
}

func TestCreateLeave_MissingReason(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	_, sessionID, studentID, _ := leaveFixture(t, svc)
	err := svc.CreateLeave(&model.LeaveApplication{StudentID: studentID, SessionID: sessionID, Type: model.LeaveTypeSick, Reason: "  "})
	assertFieldErr(t, err, "请假原因必填")
}

func TestCreateLeave_NotEnrolledRejected(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	instrID := makeInstructor(t, svc, "张老师", true)
	courseID := makeCourse(t, svc, instrID, 10, "2026-09-01", "2026-09-30")
	other := makeStudent(t, svc, "未报名学员")
	ss := makeSession(t, svc, courseID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")
	err := svc.CreateLeave(&model.LeaveApplication{StudentID: other, SessionID: ss.ID, Type: model.LeaveTypeSick, Reason: "病"})
	if err != ErrStudentInvalid {
		t.Fatalf("expected ErrStudentInvalid for non-enrolled student, got %v", err)
	}
}

func TestCreateLeave_AfterSessionEndRejected(t *testing.T) {
	// Clock after the session end_time (11:00).
	defer setClock(t, "2026-09-10 11:30:00")()
	svc := newTestService(t)
	_, sessionID, studentID, _ := leaveFixture(t, svc)
	err := svc.CreateLeave(&model.LeaveApplication{StudentID: studentID, SessionID: sessionID, Type: model.LeaveTypeSick, Reason: "病"})
	if err != ErrLeaveTooLate {
		t.Fatalf("expected ErrLeaveTooLate, got %v", err)
	}
}

// ----------------------------- Concurrency / uniqueness -----------------------------

func TestCreateLeave_DuplicatePendingRejected(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	_, sessionID, studentID, _ := leaveFixture(t, svc)
	makeLeave(t, svc, studentID, sessionID)
	err := svc.CreateLeave(&model.LeaveApplication{StudentID: studentID, SessionID: sessionID, Type: model.LeaveTypeSick, Reason: "再来一次"})
	if err != ErrDuplicate {
		t.Fatalf("expected ErrDuplicate for second pending, got %v", err)
	}
}

func TestCreateLeave_NewPendingAllowedAfterRejection(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	_, sessionID, studentID, _ := leaveFixture(t, svc)
	la := makeLeave(t, svc, studentID, sessionID)
	if err := svc.ReviewLeave(la.ID, model.LeaveStatusRejected, "材料不全", "admin"); err != nil {
		t.Fatalf("reject: %v", err)
	}
	// A fresh pending application is now allowed (the rejected one no longer blocks).
	if err := svc.CreateLeave(&model.LeaveApplication{StudentID: studentID, SessionID: sessionID, Type: model.LeaveTypeSick, Reason: "补交材料"}); err != nil {
		t.Fatalf("expected ok after rejection, got %v", err)
	}
}

// TestCreateLeave_ConcurrentUnique verifies the database-level partial unique index
// holds even when many goroutines race to insert a pending application for the
// same (student, session): exactly one must succeed.
func TestCreateLeave_ConcurrentUnique(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	_, sessionID, studentID, _ := leaveFixture(t, svc)

	const n = 25
	var wg sync.WaitGroup
	wg.Add(n)
	var ok, dup, failed int
	var mu sync.Mutex
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			err := svc.CreateLeave(&model.LeaveApplication{
				StudentID: studentID, SessionID: sessionID,
				Type: model.LeaveTypeSick, Reason: fmt.Sprintf("原因%d", i),
			})
			mu.Lock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, ErrDuplicate):
				dup++
			default:
				failed++
				t.Logf("unexpected error: %v", err)
			}
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("expected exactly 1 successful insert, got %d (dup=%d failed=%d)", ok, dup, failed)
	}
	if dup != n-1 {
		t.Fatalf("expected %d duplicates, got %d", n-1, dup)
	}
	if failed != 0 {
		t.Fatalf("expected 0 other failures, got %d", failed)
	}
	// And the table still holds at most one pending application.
	page, _ := svc.ListLeaveApplications(LeaveFilter{StudentID: studentID, SessionID: sessionID, Status: model.LeaveStatusPending}, 1, 50)
	if page.Total != 1 {
		t.Fatalf("expected 1 pending row in db, got %d", page.Total)
	}
}

// ----------------------------- Review / transaction rules -----------------------------

func TestReviewLeave_ApproveGeneratesLeaveAttendance(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	_, sessionID, studentID, _ := leaveFixture(t, svc)
	la := makeLeave(t, svc, studentID, sessionID)

	if err := svc.ReviewLeave(la.ID, model.LeaveStatusApproved, "", "admin"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	got, _ := svc.GetLeaveApplication(la.ID)
	if got.Status != model.LeaveStatusApproved || got.Operator != "admin" || got.ReviewedAt == nil {
		t.Fatalf("leave not approved: %+v", got)
	}
	// Attendance must be 'leave' (created in the same transaction).
	a, err := svc.getAttendance(sessionID, studentID)
	if err != nil || a.Status != model.AttendanceStatusLeave {
		t.Fatalf("expected leave attendance, got %+v err=%v", a, err)
	}
	if a.Corrected {
		t.Fatalf("leave-generated attendance must not be marked corrected: %+v", a)
	}
	// An audit log entry must exist.
	logs, _ := svc.ListAuditLogs(1, 50)
	found := false
	for _, l := range logs.Items {
		if l.Action == "leave_review" && l.EntityID == la.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected leave_review audit log, got %+v", logs.Items)
	}
}

func TestReviewLeave_ApproveOverwritesExistingUncorrectedAttendance(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	_, sessionID, studentID, _ := leaveFixture(t, svc)
	// A normal check-in record exists (not corrected).
	svc.RecordAttendance(&model.Attendance{SessionID: sessionID, StudentID: studentID, Status: model.AttendanceStatusNormal}, "device")
	la := makeLeave(t, svc, studentID, sessionID)

	if err := svc.ReviewLeave(la.ID, model.LeaveStatusApproved, "", "admin"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	a, _ := svc.getAttendance(sessionID, studentID)
	if a.Status != model.AttendanceStatusLeave {
		t.Fatalf("expected attendance updated to leave, got %+v", a)
	}
}

func TestReviewLeave_ApproveDoesNotOverwriteCorrectedAttendance(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	_, sessionID, studentID, _ := leaveFixture(t, svc)
	// A record created via check-in, then corrected via the correction interface.
	svc.RecordAttendance(&model.Attendance{SessionID: sessionID, StudentID: studentID, Status: model.AttendanceStatusNormal}, "device")
	if err := svc.CorrectAttendance(sessionID, studentID, model.AttendanceStatusLate, "更正为迟到", "admin"); err != nil {
		t.Fatalf("correct: %v", err)
	}
	la := makeLeave(t, svc, studentID, sessionID)

	if err := svc.ReviewLeave(la.ID, model.LeaveStatusApproved, "", "admin"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	// The corrected record must survive untouched.
	a, _ := svc.getAttendance(sessionID, studentID)
	if a.Status != model.AttendanceStatusLate || !a.Corrected {
		t.Fatalf("corrected attendance was overwritten: %+v", a)
	}
}

func TestReviewLeave_CompletedRequiresRemark(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	_, sessionID, studentID, _ := leaveFixture(t, svc)
	la := makeLeave(t, svc, studentID, sessionID)
	svc.CompleteSession(sessionID)

	if err := svc.ReviewLeave(la.ID, model.LeaveStatusApproved, "", "admin"); err != ErrLeaveRemarkRequired {
		t.Fatalf("expected ErrLeaveRemarkRequired, got %v", err)
	}
	if err := svc.ReviewLeave(la.ID, model.LeaveStatusApproved, "事后审批补充说明", "admin"); err != nil {
		t.Fatalf("approve with remark: %v", err)
	}
}

func TestReviewLeave_RejectAndRevoke(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	_, sessionID, studentID, _ := leaveFixture(t, svc)

	// Reject a pending application.
	la1 := makeLeave(t, svc, studentID, sessionID)
	if err := svc.ReviewLeave(la1.ID, model.LeaveStatusRejected, "不批准", "admin"); err != nil {
		t.Fatalf("reject: %v", err)
	}
	// Re-reviewing a rejected application is not allowed.
	if err := svc.ReviewLeave(la1.ID, model.LeaveStatusApproved, "", "admin"); err != ErrLeaveAlreadyReviewed {
		t.Fatalf("expected ErrLeaveAlreadyReviewed, got %v", err)
	}

	// Revoke an approved application.
	la2 := makeLeave(t, svc, studentID, sessionID)
	if err := svc.ReviewLeave(la2.ID, model.LeaveStatusApproved, "", "admin"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if err := svc.ReviewLeave(la2.ID, model.LeaveStatusRevoked, "误批，撤销", "admin"); err != nil {
		t.Fatalf("revoke approved: %v", err)
	}
	got, _ := svc.GetLeaveApplication(la2.ID)
	if got.Status != model.LeaveStatusRevoked {
		t.Fatalf("expected revoked, got %s", got.Status)
	}
	// Re-revoking is not allowed.
	if err := svc.ReviewLeave(la2.ID, model.LeaveStatusRevoked, "again", "admin"); err != ErrLeaveAlreadyReviewed {
		t.Fatalf("expected ErrLeaveAlreadyReviewed on re-revoke, got %v", err)
	}
}

// TestReviewLeave_ConcurrentCompletionRequiresRemark reproduces the TOCTOU race
// between leave review and session completion deterministically. The session is
// completed in the window between ReviewLeave's pre-transaction checks and its
// transaction (via the reviewIntercept seam). The in-transaction session-status
// re-read must observe the completed status and require a remark, so approving
// a now-completed session with no remark cannot slip through — the transaction
// rolls back, leaving the application, session and audit log consistent.
func TestReviewLeave_ConcurrentCompletionRequiresRemark(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	_, sessionID, studentID, _ := leaveFixture(t, svc)
	la := makeLeave(t, svc, studentID, sessionID)

	// Inject a concurrent session completion between the pre-transaction checks
	// and the review transaction. Without the in-transaction re-read this would
	// approve a now-completed session with no remark, bypassing the rule.
	prev := reviewIntercept
	reviewIntercept = func(sid int64) { svc.CompleteSession(sid) }
	t.Cleanup(func() { reviewIntercept = prev })

	if err := svc.ReviewLeave(la.ID, model.LeaveStatusApproved, "", "admin"); err != ErrLeaveRemarkRequired {
		t.Fatalf("expected ErrLeaveRemarkRequired for concurrently-completed session, got %v", err)
	}
	// The leave must remain pending: the transaction must have rolled back.
	got, _ := svc.GetLeaveApplication(la.ID)
	if got.Status != model.LeaveStatusPending {
		t.Fatalf("leave should remain pending after aborted review, got %s", got.Status)
	}
	// No attendance record should have been created by the aborted approval.
	if _, err := svc.getAttendance(sessionID, studentID); err != ErrNotFound {
		t.Fatalf("expected no attendance after aborted review, got err=%v", err)
	}
	// Retrying with a remark now succeeds (the session is completed).
	if err := svc.ReviewLeave(la.ID, model.LeaveStatusApproved, "事后审批补充说明", "admin"); err != nil {
		t.Fatalf("approve with remark after completion: %v", err)
	}
	got, _ = svc.GetLeaveApplication(la.ID)
	if got.Status != model.LeaveStatusApproved {
		t.Fatalf("expected approved after remark, got %s", got.Status)
	}
}

func TestReviewLeave_InvalidDecision(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	_, sessionID, studentID, _ := leaveFixture(t, svc)
	la := makeLeave(t, svc, studentID, sessionID)
	err := svc.ReviewLeave(la.ID, "maybe", "", "admin")
	assertFieldErr(t, err, "审批动作无效")
}

func TestReviewLeave_NotFound(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	if err := svc.ReviewLeave(9999, model.LeaveStatusApproved, "", "admin"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

// ----------------------------- Listing & statistics -----------------------------

func TestListLeaveApplications_Filters(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	courseID, sessionID, s1, _ := leaveFixture(t, svc)
	// Second course / student for filter contrast.
	instr2 := makeInstructor(t, svc, "李老师", true)
	course2 := makeCourse(t, svc, instr2, 10, "2026-09-01", "2026-09-30")
	s2 := makeStudent(t, svc, "学员乙")
	svc.CreateEnrollment(&model.Enrollment{StudentID: s2, CourseID: course2}, "op")
	ss2 := makeSession(t, svc, course2, "2026-09-12 09:00:00", "2026-09-12 11:00:00")

	_ = makeLeave(t, svc, s1, sessionID) // course1, pending
	la2 := makeLeave(t, svc, s2, ss2.ID) // course2, pending
	svc.ReviewLeave(la2.ID, model.LeaveStatusApproved, "", "admin")

	if p, _ := svc.ListLeaveApplications(LeaveFilter{CourseID: courseID}, 1, 50); p.Total != 1 {
		t.Fatalf("course filter: expected 1, got %d", p.Total)
	}
	if p, _ := svc.ListLeaveApplications(LeaveFilter{SessionID: ss2.ID}, 1, 50); p.Total != 1 {
		t.Fatalf("session filter: expected 1, got %d", p.Total)
	}
	if p, _ := svc.ListLeaveApplications(LeaveFilter{StudentID: s1}, 1, 50); p.Total != 1 {
		t.Fatalf("student filter: expected 1, got %d", p.Total)
	}
	if p, _ := svc.ListLeaveApplications(LeaveFilter{Status: model.LeaveStatusApproved}, 1, 50); p.Total != 1 {
		t.Fatalf("status filter: expected 1 approved, got %d", p.Total)
	}
	if p, _ := svc.ListLeaveApplications(LeaveFilter{Status: model.LeaveStatusPending}, 1, 50); p.Total != 1 {
		t.Fatalf("status filter: expected 1 pending, got %d", p.Total)
	}
	if p, _ := svc.ListLeaveApplications(LeaveFilter{}, 1, 50); p.Total != 2 {
		t.Fatalf("all filter: expected 2, got %d", p.Total)
	}
	// Pagination bounds.
	if p, _ := svc.ListLeaveApplications(LeaveFilter{}, 1, 1); p.Total != 2 || len(p.Items) != 1 || p.Page != 1 {
		t.Fatalf("pagination: total=%d items=%d page=%d", p.Total, len(p.Items), p.Page)
	}
}

func TestLeaveStatistics(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	courseID, sessionID, s1, _ := leaveFixture(t, svc)
	// Two extra sessions on the same course for additional leaves.
	ss2 := makeSession(t, svc, courseID, "2026-09-13 09:00:00", "2026-09-13 11:00:00")
	ss3 := makeSession(t, svc, courseID, "2026-09-14 09:00:00", "2026-09-14 11:00:00")

	la1 := makeLeave(t, svc, s1, sessionID) // sick, will be approved
	_ = makeLeave(t, svc, s1, ss2.ID)       // sick, stays pending
	la3 := &model.LeaveApplication{StudentID: s1, SessionID: ss3.ID, Type: model.LeaveTypePersonal, Reason: "事假原因"}
	svc.CreateLeave(la3)
	svc.ReviewLeave(la1.ID, model.LeaveStatusApproved, "", "admin")
	svc.ReviewLeave(la3.ID, model.LeaveStatusRejected, "不同意", "admin")

	r, err := svc.LeaveStatistics(courseID)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if r.Total != 3 || r.Approved != 1 || r.Rejected != 1 || r.Pending != 1 {
		t.Fatalf("unexpected counts: %+v", r)
	}
	if r.ByType[model.LeaveTypeSick] != 2 || r.ByType[model.LeaveTypePersonal] != 1 {
		t.Fatalf("unexpected by-type: %+v", r.ByType)
	}

	// Global stats (no course filter) must equal the course-scoped stats here.
	g, err := svc.LeaveStatistics(0)
	if err != nil || g.Total != 3 {
		t.Fatalf("global stats: %+v err=%v", g, err)
	}
}
