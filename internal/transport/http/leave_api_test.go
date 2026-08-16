package http

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/benzhi/training-attendance/internal/service"
)

// pinClockFor pins the service clock for a single test and restores it on cleanup.
func pinClockFor(t *testing.T, ts string) {
	t.Helper()
	prev := service.Clock
	service.Clock = func() time.Time { return parseT(ts) }
	t.Cleanup(func() { service.Clock = prev })
}

// createLeave submits a leave application and returns its id (0 on failure).
func createLeave(t *testing.T, h http.Handler, studentID, sessionID int64) int64 {
	t.Helper()
	r := do(t, h, "POST", "/api/leaves", map[string]any{
		"student_id": studentID, "session_id": sessionID,
		"type": "sick", "reason": "感冒", "attachment": "https://files/sick.png",
	}, "student-app")
	if r.Code != 0 {
		t.Fatalf("create leave failed: %s", r.raw)
	}
	return r.idOf()
}

// ----------------------------- Tests -----------------------------

func TestLeave_CreateAndGet(t *testing.T) {
	h := newTestServer(t) // clock pinned to 2026-09-10 09:05
	_, sessionID, _, s1, _ := seedCourse(t, h)
	id := createLeave(t, h, s1, sessionID)

	r := do(t, h, "GET", "/api/leaves/"+itoa(id), nil, "")
	if r.Code != 0 || r.status != http.StatusOK {
		t.Fatalf("get leave: %s", r.raw)
	}
	if !strings.Contains(r.raw, `"status":"pending"`) || !strings.Contains(r.raw, `"type":"sick"`) {
		t.Fatalf("unexpected leave body: %s", r.raw)
	}
}

func TestLeave_ValidationErrors(t *testing.T) {
	h := newTestServer(t)
	_, sessionID, _, s1, _ := seedCourse(t, h)
	// Invalid type.
	if r := do(t, h, "POST", "/api/leaves", map[string]any{
		"student_id": s1, "session_id": sessionID, "type": "vacation", "reason": "x",
	}, ""); r.Code != 1001 || r.Errors["type"] == "" {
		t.Fatalf("expected type field error, got %s", r.raw)
	}
	// Missing reason.
	if r := do(t, h, "POST", "/api/leaves", map[string]any{
		"student_id": s1, "session_id": sessionID, "type": "sick", "reason": "",
	}, ""); r.Code != 1001 || r.Errors["reason"] == "" {
		t.Fatalf("expected reason field error, got %s", r.raw)
	}
}

func TestLeave_NotEnrolledConflict(t *testing.T) {
	h := newTestServer(t)
	_, sessionID, _, _, _ := seedCourse(t, h)
	other := do(t, h, "POST", "/api/students", map[string]any{"name": "未报名"}, "").idOf()
	if r := do(t, h, "POST", "/api/leaves", map[string]any{
		"student_id": other, "session_id": sessionID, "type": "sick", "reason": "x",
	}, ""); r.Code != 1004 {
		t.Fatalf("expected business error for non-enrolled, got %s", r.raw)
	}
}

func TestLeave_AfterSessionEnd(t *testing.T) {
	h := newTestServer(t)                 // pins clock to 09:05
	pinClockFor(t, "2026-09-10 11:30:00") // move past the 11:00 session end
	_, sessionID, _, s1, _ := seedCourse(t, h)
	if r := do(t, h, "POST", "/api/leaves", map[string]any{
		"student_id": s1, "session_id": sessionID, "type": "sick", "reason": "x",
	}, ""); r.Code != 1004 {
		t.Fatalf("expected business error (too late), got %s", r.raw)
	}
}

func TestLeave_DuplicatePendingConflict(t *testing.T) {
	h := newTestServer(t)
	_, sessionID, _, s1, _ := seedCourse(t, h)
	createLeave(t, h, s1, sessionID)
	r := do(t, h, "POST", "/api/leaves", map[string]any{
		"student_id": s1, "session_id": sessionID, "type": "personal", "reason": "again",
	}, "")
	if r.Code != 1003 {
		t.Fatalf("expected duplicate conflict, got %s", r.raw)
	}
}

func TestLeave_ApproveFlowUpdatesAttendance(t *testing.T) {
	h := newTestServer(t)
	_, sessionID, _, s1, _ := seedCourse(t, h)
	id := createLeave(t, h, s1, sessionID)

	// Approve the application.
	if r := do(t, h, "POST", "/api/leaves/"+itoa(id)+"/review", map[string]any{"decision": "approved"}, "admin"); r.Code != 0 {
		t.Fatalf("review: %s", r.raw)
	}
	// The leave application must be approved.
	if r := do(t, h, "GET", "/api/leaves/"+itoa(id), nil, ""); !strings.Contains(r.raw, `"status":"approved"`) {
		t.Fatalf("leave not approved: %s", r.raw)
	}
	// Attendance must be 'leave', created in the same transaction.
	ar := do(t, h, "GET", "/api/sessions/"+itoa(sessionID)+"/attendance", nil, "")
	if !strings.Contains(ar.raw, `"status":"leave"`) {
		t.Fatalf("expected leave attendance, got %s", ar.raw)
	}
}

func TestLeave_ApproveDoesNotOverwriteCorrected(t *testing.T) {
	h := newTestServer(t)
	_, sessionID, _, s1, _ := seedCourse(t, h)
	// Check in, then correct via the correction interface (marks corrected=1).
	do(t, h, "POST", "/api/sessions/"+itoa(sessionID)+"/attendance", map[string]any{"student_id": s1, "status": "normal"}, "device")
	do(t, h, "PUT", "/api/sessions/"+itoa(sessionID)+"/attendance/"+itoa(s1)+"/correct", map[string]any{"status": "normal", "reason": "更正备注"}, "admin")
	id := createLeave(t, h, s1, sessionID)
	// Approve must not overwrite the corrected record.
	if r := do(t, h, "POST", "/api/leaves/"+itoa(id)+"/review", map[string]any{"decision": "approved"}, "admin"); r.Code != 0 {
		t.Fatalf("review: %s", r.raw)
	}
	ar := do(t, h, "GET", "/api/sessions/"+itoa(sessionID)+"/attendance", nil, "")
	if !strings.Contains(ar.raw, `"status":"normal"`) {
		t.Fatalf("corrected attendance was overwritten: %s", ar.raw)
	}
}

func TestLeave_CompletedRequiresRemark(t *testing.T) {
	h := newTestServer(t)
	_, sessionID, _, s1, _ := seedCourse(t, h)
	id := createLeave(t, h, s1, sessionID)
	do(t, h, "POST", "/api/sessions/"+itoa(sessionID)+"/complete", nil, "admin")

	if r := do(t, h, "POST", "/api/leaves/"+itoa(id)+"/review", map[string]any{"decision": "approved"}, "admin"); r.Code != 1004 {
		t.Fatalf("expected business error (remark required), got %s", r.raw)
	}
	if r := do(t, h, "POST", "/api/leaves/"+itoa(id)+"/review", map[string]any{"decision": "approved", "remark": "事后补充"}, "admin"); r.Code != 0 {
		t.Fatalf("review with remark: %s", r.raw)
	}
}

func TestLeave_RejectAndReapproveBlocked(t *testing.T) {
	h := newTestServer(t)
	_, sessionID, _, s1, _ := seedCourse(t, h)
	id := createLeave(t, h, s1, sessionID)
	do(t, h, "POST", "/api/leaves/"+itoa(id)+"/review", map[string]any{"decision": "rejected", "remark": "no"}, "admin")
	// Re-reviewing the rejected application must fail.
	if r := do(t, h, "POST", "/api/leaves/"+itoa(id)+"/review", map[string]any{"decision": "approved"}, "admin"); r.Code != 1003 {
		t.Fatalf("expected conflict on re-review, got %s", r.raw)
	}
}

func TestLeave_ListFilters(t *testing.T) {
	h := newTestServer(t)
	courseID, sessionID, _, s1, _ := seedCourse(t, h)
	id := createLeave(t, h, s1, sessionID)
	do(t, h, "POST", "/api/leaves/"+itoa(id)+"/review", map[string]any{"decision": "approved"}, "admin")

	// Filter by course.
	if r := do(t, h, "GET", "/api/leaves?course_id="+itoa(courseID), nil, ""); r.Code != 0 || !strings.Contains(r.raw, `"total":1`) {
		t.Fatalf("list by course: %s", r.raw)
	}
	// Filter by status=approved.
	if r := do(t, h, "GET", "/api/leaves?status=approved", nil, ""); !strings.Contains(r.raw, `"total":1`) {
		t.Fatalf("expected 1 approved, got %s", r.raw)
	}
	// Filter by status=pending (none after approval).
	if r := do(t, h, "GET", "/api/leaves?status=pending", nil, ""); !strings.Contains(r.raw, `"total":0`) {
		t.Fatalf("expected 0 pending, got %s", r.raw)
	}
	// Filter by student + session.
	if r := do(t, h, "GET", "/api/leaves?student_id="+itoa(s1)+"&session_id="+itoa(sessionID), nil, ""); !strings.Contains(r.raw, `"total":1`) {
		t.Fatalf("expected 1 by student+session, got %s", r.raw)
	}
}

func TestLeave_Stats(t *testing.T) {
	h := newTestServer(t)
	courseID, sessionID, _, s1, _ := seedCourse(t, h)
	id := createLeave(t, h, s1, sessionID)
	do(t, h, "POST", "/api/leaves/"+itoa(id)+"/review", map[string]any{"decision": "approved"}, "admin")

	r := do(t, h, "GET", "/api/leave-stats?course_id="+itoa(courseID), nil, "")
	if r.Code != 0 {
		t.Fatalf("stats: %s", r.raw)
	}
	if !strings.Contains(r.raw, `"total":1`) || !strings.Contains(r.raw, `"approved":1`) {
		t.Fatalf("unexpected stats: %s", r.raw)
	}
	if !strings.Contains(r.raw, `"sick":1`) {
		t.Fatalf("expected by_type sick=1: %s", r.raw)
	}
}

func TestLeave_ReviewInvalidDecision(t *testing.T) {
	h := newTestServer(t)
	_, sessionID, _, s1, _ := seedCourse(t, h)
	id := createLeave(t, h, s1, sessionID)
	if r := do(t, h, "POST", "/api/leaves/"+itoa(id)+"/review", map[string]any{"decision": "maybe"}, "admin"); r.Code != 1001 || r.Errors["decision"] == "" {
		t.Fatalf("expected decision field error, got %s", r.raw)
	}
}
