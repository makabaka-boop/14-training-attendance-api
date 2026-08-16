package http

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/benzhi/training-attendance/internal/service"
	"github.com/benzhi/training-attendance/internal/store"
)

// newTestServer builds a router backed by an in-memory SQLite store.
func newTestServer(t *testing.T) http.Handler {
	t.Helper()
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := s.SeedCategories(); err != nil {
		t.Fatalf("seed: %v", err)
	}
	t.Cleanup(func() { s.DB.Close() })
	svc := service.New(s)
	// Pin the clock so date-dependent rules are stable.
	prev := service.Clock
	service.Clock = func() time.Time { return parseT("2026-09-10 09:05:00") }
	t.Cleanup(func() { service.Clock = prev })
	return Router(svc)
}

func parseT(s string) time.Time {
	t, _ := time.Parse("2006-01-02 15:04:05", s)
	return t.UTC()
}

// do performs a request and returns the decoded response body.
func do(t *testing.T, h http.Handler, method, path string, body any, op string) *respBody {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Content-Type", "application/json")
	if op != "" {
		req.Header.Set("X-Operator", op)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	out := &respBody{status: w.Code}
	if w.Body.Len() > 0 {
		_ = json.Unmarshal(w.Body.Bytes(), out)
	}
	out.raw = w.Body.String()
	return out
}

type respBody struct {
	Code    int               `json:"code"`
	Message string            `json:"message"`
	Data    json.RawMessage   `json:"data"`
	Errors  map[string]string `json:"errors"`
	status  int
	raw     string
}

func (r *respBody) idOf() int64 {
	var m map[string]any
	_ = json.Unmarshal(r.Data, &m)
	if v, ok := m["id"].(float64); ok {
		return int64(v)
	}
	return 0
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}

// seedCourse creates an instructor + course + 2 enrolled students + 1 session.
func seedCourse(t *testing.T, h http.Handler) (courseID, sessionID, instrID, s1, s2 int64) {
	t.Helper()
	instrID = do(t, h, "POST", "/api/instructors", map[string]any{"name": "张老师", "enabled": true}, "alice").idOf()
	courseID = do(t, h, "POST", "/api/courses", map[string]any{
		"title": "Go语言入门", "instructor_id": instrID, "capacity": 20,
		"start_date": "2026-09-01", "end_date": "2026-09-30",
	}, "alice").idOf()
	s1 = do(t, h, "POST", "/api/students", map[string]any{"name": "学员甲"}, "alice").idOf()
	s2 = do(t, h, "POST", "/api/students", map[string]any{"name": "学员乙"}, "alice").idOf()
	do(t, h, "POST", "/api/enrollments", map[string]any{"student_id": s1, "course_id": courseID}, "alice")
	do(t, h, "POST", "/api/enrollments", map[string]any{"student_id": s2, "course_id": courseID}, "alice")
	sessionID = do(t, h, "POST", "/api/courses/"+itoa(courseID)+"/sessions", map[string]any{
		"title": "第一节", "start_time": "2026-09-10T09:00:00Z", "end_time": "2026-09-10T11:00:00Z",
	}, "alice").idOf()
	return
}

// ----------------------------- Tests -----------------------------

func TestHealth(t *testing.T) {
	h := newTestServer(t)
	r := do(t, h, "GET", "/health", nil, "")
	if r.status != http.StatusOK || r.Code != 0 {
		t.Fatalf("health: status=%d code=%d body=%s", r.status, r.Code, r.raw)
	}
}

func TestCreateCourse_ValidationErrors(t *testing.T) {
	h := newTestServer(t)
	r := do(t, h, "POST", "/api/courses", map[string]any{
		"instructor_id": 1, "capacity": 10, "start_date": "2026-09-01", "end_date": "2026-09-30",
	}, "")
	if r.status != http.StatusBadRequest || len(r.Errors) == 0 {
		t.Fatalf("expected validation error, got status=%d body=%s", r.status, r.raw)
	}
	r = do(t, h, "POST", "/api/courses", map[string]any{
		"title": "C", "instructor_id": 1, "capacity": 201, "start_date": "2026-09-01", "end_date": "2026-09-30",
	}, "")
	if r.Errors["capacity"] == "" {
		t.Fatalf("expected capacity field error, got %s", r.raw)
	}
}

func TestCreateCourse_InstructorNotEnabled(t *testing.T) {
	h := newTestServer(t)
	instrID := do(t, h, "POST", "/api/instructors", map[string]any{"name": "停用讲师", "enabled": false}, "").idOf()
	r := do(t, h, "POST", "/api/courses", map[string]any{
		"title": "C", "instructor_id": instrID, "capacity": 10,
		"start_date": "2026-09-01", "end_date": "2026-09-30",
	}, "")
	if r.Code != 1004 {
		t.Fatalf("expected business error for disabled instructor, got %s", r.raw)
	}
}

func TestEnrollment_DuplicateAndFull(t *testing.T) {
	h := newTestServer(t)
	courseID, _, instrID, s1, _ := seedCourse(t, h)
	if r := do(t, h, "POST", "/api/enrollments", map[string]any{"student_id": s1, "course_id": courseID}, ""); r.Code != 1003 {
		t.Fatalf("expected duplicate conflict, got %s", r.raw)
	}
	do(t, h, "PUT", "/api/courses/"+itoa(courseID), map[string]any{
		"title": "Go语言入门", "instructor_id": instrID, "capacity": 2,
		"start_date": "2026-09-01", "end_date": "2026-09-30",
	}, "")
	s3 := do(t, h, "POST", "/api/students", map[string]any{"name": "学员丙"}, "").idOf()
	if r := do(t, h, "POST", "/api/enrollments", map[string]any{"student_id": s3, "course_id": courseID}, ""); r.Code != 1003 {
		t.Fatalf("expected full conflict, got %s", r.raw)
	}
}

func TestSessionOverlap(t *testing.T) {
	h := newTestServer(t)
	courseID, _, _, _, _ := seedCourse(t, h)
	r := do(t, h, "POST", "/api/courses/"+itoa(courseID)+"/sessions", map[string]any{
		"title": "冲突", "start_time": "2026-09-10T10:00:00Z", "end_time": "2026-09-10T12:00:00Z",
	}, "")
	if r.Code != 1003 {
		t.Fatalf("expected overlap conflict, got %s", r.raw)
	}
}

func TestSessionOutOfRange(t *testing.T) {
	h := newTestServer(t)
	courseID, _, _, _, _ := seedCourse(t, h)
	r := do(t, h, "POST", "/api/courses/"+itoa(courseID)+"/sessions", map[string]any{
		"title": "越界", "start_time": "2026-08-15T09:00:00Z", "end_time": "2026-08-15T11:00:00Z",
	}, "")
	if r.Code != 1001 {
		t.Fatalf("expected validation error for out-of-range session, got %s", r.raw)
	}
}

func TestCheckInFlow_NormalThenDuplicate(t *testing.T) {
	h := newTestServer(t)
	_, sessionID, _, s1, _ := seedCourse(t, h)
	r := do(t, h, "POST", "/api/sessions/"+itoa(sessionID)+"/attendance", map[string]any{
		"student_id": s1, "status": "normal",
	}, "device-1")
	if r.Code != 0 || r.status != http.StatusCreated {
		t.Fatalf("expected created, got %s", r.raw)
	}
	r = do(t, h, "POST", "/api/sessions/"+itoa(sessionID)+"/attendance", map[string]any{
		"student_id": s1, "status": "late",
	}, "device-1")
	if r.Code != 1003 {
		t.Fatalf("expected duplicate conflict, got %s", r.raw)
	}
}

func TestCorrection_CompletedNeedsReason(t *testing.T) {
	h := newTestServer(t)
	_, sessionID, _, s1, _ := seedCourse(t, h)
	do(t, h, "POST", "/api/sessions/"+itoa(sessionID)+"/attendance", map[string]any{"student_id": s1, "status": "normal"}, "device-1")
	do(t, h, "POST", "/api/sessions/"+itoa(sessionID)+"/complete", nil, "alice")
	if r := do(t, h, "PUT", "/api/sessions/"+itoa(sessionID)+"/attendance/"+itoa(s1)+"/correct", map[string]any{"status": "late", "reason": ""}, "alice"); r.Code != 1004 {
		t.Fatalf("expected business error (needs reason), got %s", r.raw)
	}
	if r := do(t, h, "PUT", "/api/sessions/"+itoa(sessionID)+"/attendance/"+itoa(s1)+"/correct", map[string]any{"status": "late", "reason": "学员迟到说明"}, "alice"); r.Code != 0 {
		t.Fatalf("expected ok correction, got %s", r.raw)
	}
}

func TestFilter_DateRangeIncomplete(t *testing.T) {
	h := newTestServer(t)
	seedCourse(t, h)
	if r := do(t, h, "GET", "/api/courses?start_date=2026-09-01", nil, ""); r.Code != 1005 {
		t.Fatalf("expected date range error, got %s", r.raw)
	}
	if r := do(t, h, "GET", "/api/courses?start_date=2026-09-01&end_date=2026-09-30", nil, ""); r.Code != 0 {
		t.Fatalf("expected ok with complete range, got %s", r.raw)
	}
}

func TestListEnrollments_FilterByCourse(t *testing.T) {
	h := newTestServer(t)
	courseID, _, _, _, _ := seedCourse(t, h)
	r := do(t, h, "GET", "/api/enrollments?course_id="+itoa(courseID), nil, "")
	if r.Code != 0 {
		t.Fatalf("expected ok, got %s", r.raw)
	}
	var page struct {
		Total int64 `json:"total"`
	}
	_ = json.Unmarshal(r.Data, &page)
	if page.Total != 2 {
		t.Fatalf("expected 2 enrollments, got %d", page.Total)
	}
}

func TestSoftDelete_StudentThenNotFound(t *testing.T) {
	h := newTestServer(t)
	id := do(t, h, "POST", "/api/students", map[string]any{"name": "临时学员"}, "").idOf()
	do(t, h, "DELETE", "/api/students/"+itoa(id), nil, "")
	if r := do(t, h, "GET", "/api/students/"+itoa(id), nil, ""); r.Code != 1002 {
		t.Fatalf("expected not-found after soft delete, got %s", r.raw)
	}
}

func TestUnifiedResponseShape(t *testing.T) {
	h := newTestServer(t)
	r := do(t, h, "GET", "/api/categories", nil, "")
	if r.Code != 0 || r.Message == "" {
		t.Fatalf("expected code=0 and message, got %s", r.raw)
	}
	if !strings.Contains(r.raw, `"code":0`) || !strings.Contains(r.raw, `"message":"ok"`) {
		t.Fatalf("response missing unified envelope: %s", r.raw)
	}
}

// ----------------------------- Waitlist -----------------------------

// fillCourseHTTP enrolls `capacity` students so the course is full.
func fillCourseHTTP(t *testing.T, h http.Handler, courseID, instrID int64, capacity int) []int64 {
	t.Helper()
	ids := make([]int64, 0, capacity)
	for i := 0; i < capacity; i++ {
		sid := do(t, h, "POST", "/api/students", map[string]any{"name": "学员"}, "").idOf()
		do(t, h, "POST", "/api/enrollments", map[string]any{"student_id": sid, "course_id": courseID}, "")
		ids = append(ids, sid)
	}
	return ids
}

// makeFullCourse creates a course at capacity 1 and fills it, returning the
// course id and the one enrolled student id.
func makeFullCourse(t *testing.T, h http.Handler) (courseID, enrolled int64) {
	t.Helper()
	instrID := do(t, h, "POST", "/api/instructors", map[string]any{"name": "张老师", "enabled": true}, "alice").idOf()
	courseID = do(t, h, "POST", "/api/courses", map[string]any{
		"title": "Go入门", "instructor_id": instrID, "capacity": 1,
		"start_date": "2026-09-01", "end_date": "2026-09-30",
	}, "alice").idOf()
	enrolled = fillCourseHTTP(t, h, courseID, instrID, 1)[0]
	return
}

func TestWaitlist_JoinLeaveList(t *testing.T) {
	h := newTestServer(t)
	cID, _ := makeFullCourse(t, h)
	w1 := do(t, h, "POST", "/api/students", map[string]any{"name": "候补甲", "phone": "13800000010"}, "").idOf()
	w2 := do(t, h, "POST", "/api/students", map[string]any{"name": "候补乙"}, "").idOf()

	// Join waitlist.
	r := do(t, h, "POST", "/api/courses/"+itoa(cID)+"/waitlist", map[string]any{"student_id": w1}, "")
	if r.Code != 0 || r.status != http.StatusCreated {
		t.Fatalf("join w1: %s", r.raw)
	}
	var entry struct {
		Position int    `json:"position"`
		Status   string `json:"status"`
		Contact  string `json:"contact"`
	}
	_ = json.Unmarshal(r.Data, &entry)
	if entry.Position != 1 || entry.Status != "waiting" || entry.Contact != "13800000010" {
		t.Fatalf("unexpected entry: %+v raw=%s", entry, r.raw)
	}
	do(t, h, "POST", "/api/courses/"+itoa(cID)+"/waitlist", map[string]any{"student_id": w2}, "")

	// Duplicate join rejected.
	if r := do(t, h, "POST", "/api/courses/"+itoa(cID)+"/waitlist", map[string]any{"student_id": w1}, ""); r.Code != 1003 {
		t.Fatalf("expected duplicate conflict, got %s", r.raw)
	}

	// List ordered by position.
	r = do(t, h, "GET", "/api/courses/"+itoa(cID)+"/waitlist?page=1&size=10", nil, "")
	var page struct {
		Total int64 `json:"total"`
		Items []struct {
			StudentID int64 `json:"student_id"`
			Position  int   `json:"position"`
		} `json:"items"`
	}
	_ = json.Unmarshal(r.Data, &page)
	if page.Total != 2 || page.Items[0].StudentID != w1 || page.Items[1].StudentID != w2 {
		t.Fatalf("list order wrong: %+v", page)
	}

	// Leave waitlist.
	if r := do(t, h, "DELETE", "/api/courses/"+itoa(cID)+"/waitlist?student_id="+itoa(w1), nil, ""); r.Code != 0 {
		t.Fatalf("leave: %s", r.raw)
	}
	// w1 can now rejoin.
	if r := do(t, h, "POST", "/api/courses/"+itoa(cID)+"/waitlist", map[string]any{"student_id": w1}, ""); r.Code != 0 {
		t.Fatalf("rejoin after leave: %s", r.raw)
	}
}

func TestWaitlist_JoinRejectedWhenNotFull(t *testing.T) {
	h := newTestServer(t)
	instrID := do(t, h, "POST", "/api/instructors", map[string]any{"name": "张老师", "enabled": true}, "").idOf()
	cID := do(t, h, "POST", "/api/courses", map[string]any{
		"title": "C", "instructor_id": instrID, "capacity": 2,
		"start_date": "2026-09-01", "end_date": "2026-09-30",
	}, "").idOf()
	sid := do(t, h, "POST", "/api/students", map[string]any{"name": "甲"}, "").idOf()
	// Course not full -> joining waitlist is a business error.
	if r := do(t, h, "POST", "/api/courses/"+itoa(cID)+"/waitlist", map[string]any{"student_id": sid}, ""); r.Code != 1004 {
		t.Fatalf("expected business error for non-full course, got %s", r.raw)
	}
}

func TestWaitlist_JoinRejectedWhenEnrolled(t *testing.T) {
	h := newTestServer(t)
	cID, enrolled := makeFullCourse(t, h)
	// Already enrolled -> cannot join waitlist (conflict).
	if r := do(t, h, "POST", "/api/courses/"+itoa(cID)+"/waitlist", map[string]any{"student_id": enrolled}, ""); r.Code != 1003 {
		t.Fatalf("expected conflict for enrolled student, got %s", r.raw)
	}
}

func TestWaitlist_Reorder(t *testing.T) {
	h := newTestServer(t)
	cID, _ := makeFullCourse(t, h)
	w1 := do(t, h, "POST", "/api/students", map[string]any{"name": "甲"}, "").idOf()
	w2 := do(t, h, "POST", "/api/students", map[string]any{"name": "乙"}, "").idOf()
	w3 := do(t, h, "POST", "/api/students", map[string]any{"name": "丙"}, "").idOf()
	for _, s := range []int64{w1, w2, w3} {
		do(t, h, "POST", "/api/courses/"+itoa(cID)+"/waitlist", map[string]any{"student_id": s}, "")
	}
	// Fetch current ids.
	r := do(t, h, "GET", "/api/courses/"+itoa(cID)+"/waitlist", nil, "")
	var page struct {
		Items []struct {
			ID int64 `json:"id"`
		} `json:"items"`
	}
	_ = json.Unmarshal(r.Data, &page)
	if len(page.Items) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(page.Items))
	}
	// Reverse order.
	newOrder := []int64{page.Items[2].ID, page.Items[0].ID, page.Items[1].ID}
	if r := do(t, h, "PUT", "/api/courses/"+itoa(cID)+"/waitlist/reorder", map[string]any{"ordered_ids": newOrder}, "admin"); r.Code != 0 {
		t.Fatalf("reorder: %s", r.raw)
	}
	r = do(t, h, "GET", "/api/courses/"+itoa(cID)+"/waitlist", nil, "")
	var after struct {
		Items []struct {
			StudentID int64 `json:"student_id"`
			Position  int   `json:"position"`
		} `json:"items"`
	}
	_ = json.Unmarshal(r.Data, &after)
	if after.Items[0].StudentID != w3 || after.Items[1].StudentID != w1 || after.Items[2].StudentID != w2 {
		t.Fatalf("reorder not applied: %+v", after.Items)
	}
}

func TestWaitlist_Stats(t *testing.T) {
	h := newTestServer(t)
	cID, _ := makeFullCourse(t, h)
	w1 := do(t, h, "POST", "/api/students", map[string]any{"name": "甲"}, "").idOf()
	do(t, h, "POST", "/api/courses/"+itoa(cID)+"/waitlist", map[string]any{"student_id": w1}, "")
	r := do(t, h, "GET", "/api/courses/"+itoa(cID)+"/waitlist/stats", nil, "")
	if r.Code != 0 {
		t.Fatalf("stats: %s", r.raw)
	}
	var s struct {
		Capacity     int    `json:"capacity"`
		Enrolled     int    `json:"enrolled"`
		Remaining    int    `json:"remaining"`
		WaitingCount int    `json:"waiting_count"`
		NextInLine   *int64 `json:"next_in_line"`
	}
	_ = json.Unmarshal(r.Data, &s)
	if s.Capacity != 1 || s.Enrolled != 1 || s.Remaining != 0 || s.WaitingCount != 1 || s.NextInLine == nil || *s.NextInLine != w1 {
		t.Fatalf("unexpected stats: %+v", s)
	}
}

func TestWaitlist_AutoPromotionOnCancel(t *testing.T) {
	h := newTestServer(t)
	cID, enrolled := makeFullCourse(t, h)
	waiter := do(t, h, "POST", "/api/students", map[string]any{"name": "候补甲"}, "").idOf()
	do(t, h, "POST", "/api/courses/"+itoa(cID)+"/waitlist", map[string]any{"student_id": waiter}, "")

	// Find the enrolled student's enrollment id.
	er := do(t, h, "GET", "/api/enrollments?course_id="+itoa(cID), nil, "")
	var epage struct {
		Items []struct {
			ID        int64 `json:"id"`
			StudentID int64 `json:"student_id"`
		} `json:"items"`
	}
	_ = json.Unmarshal(er.Data, &epage)
	var eID int64
	for _, e := range epage.Items {
		if e.StudentID == enrolled {
			eID = e.ID
		}
	}
	if eID == 0 {
		t.Fatalf("enrollment not found")
	}
	// Cancel -> waiter auto-promoted.
	if r := do(t, h, "POST", "/api/enrollments/"+itoa(eID)+"/cancel", nil, "alice"); r.Code != 0 {
		t.Fatalf("cancel: %s", r.raw)
	}
	// Waiter is now enrolled.
	er = do(t, h, "GET", "/api/enrollments?course_id="+itoa(cID)+"&status=enrolled", nil, "")
	var after struct {
		Items []struct {
			StudentID int64 `json:"student_id"`
		} `json:"items"`
	}
	_ = json.Unmarshal(er.Data, &after)
	var saw bool
	for _, e := range after.Items {
		if e.StudentID == waiter {
			saw = true
		}
	}
	if !saw {
		t.Fatalf("waiter was not promoted to enrollment: %+v", after.Items)
	}
	// A promotion notification exists.
	nr := do(t, h, "GET", "/api/notifications?course_id="+itoa(cID), nil, "")
	if nr.Code != 0 {
		t.Fatalf("notifications: %s", nr.raw)
	}
	var npage struct {
		Total int64 `json:"total"`
	}
	_ = json.Unmarshal(nr.Data, &npage)
	if npage.Total != 1 {
		t.Fatalf("expected 1 notification, got %d", npage.Total)
	}
	// Stats reflect full again after promotion.
	sr := do(t, h, "GET", "/api/courses/"+itoa(cID)+"/waitlist/stats", nil, "")
	var s struct {
		Remaining    int `json:"remaining"`
		WaitingCount int `json:"waiting_count"`
	}
	_ = json.Unmarshal(sr.Data, &s)
	if s.Remaining != 0 || s.WaitingCount != 0 {
		t.Fatalf("expected 0 remaining and 0 waiting after promotion, got %+v", s)
	}
}

// makeFullCourseWithInstr creates a capacity-1 full course, returning the course
// id, the enrolled student id, and the instructor id (needed for PUT bodies).
func makeFullCourseWithInstr(t *testing.T, h http.Handler) (courseID, enrolled, instrID int64) {
	t.Helper()
	instrID = do(t, h, "POST", "/api/instructors", map[string]any{"name": "张老师", "enabled": true}, "alice").idOf()
	courseID = do(t, h, "POST", "/api/courses", map[string]any{
		"title": "Go入门", "instructor_id": instrID, "capacity": 1,
		"start_date": "2026-09-01", "end_date": "2026-09-30",
	}, "alice").idOf()
	enrolled = do(t, h, "POST", "/api/students", map[string]any{"name": "学员甲"}, "").idOf()
	do(t, h, "POST", "/api/enrollments", map[string]any{"student_id": enrolled, "course_id": courseID}, "")
	return
}

func TestUpdateCourse_ExpandPromotesWaitlist(t *testing.T) {
	h := newTestServer(t)
	cID, _, instrID := makeFullCourseWithInstr(t, h)
	waiter := do(t, h, "POST", "/api/students", map[string]any{"name": "候补甲"}, "").idOf()
	do(t, h, "POST", "/api/courses/"+itoa(cID)+"/waitlist", map[string]any{"student_id": waiter}, "")

	// Expand capacity 1 -> 2 via the course update path.
	r := do(t, h, "PUT", "/api/courses/"+itoa(cID), map[string]any{
		"title": "Go入门", "instructor_id": instrID, "capacity": 2,
		"start_date": "2026-09-01", "end_date": "2026-09-30",
	}, "alice")
	if r.Code != 0 {
		t.Fatalf("update course: %s", r.raw)
	}
	// Waiter auto-promoted to enrolled.
	er := do(t, h, "GET", "/api/enrollments?course_id="+itoa(cID)+"&status=enrolled", nil, "")
	var after struct {
		Items []struct {
			StudentID int64 `json:"student_id"`
		} `json:"items"`
	}
	_ = json.Unmarshal(er.Data, &after)
	var saw bool
	for _, e := range after.Items {
		if e.StudentID == waiter {
			saw = true
		}
	}
	if !saw {
		t.Fatalf("waiter was not promoted on capacity expand: %+v", after.Items)
	}
	// One promotion notification written in the same transaction.
	nr := do(t, h, "GET", "/api/notifications?course_id="+itoa(cID), nil, "")
	var npage struct {
		Total int64 `json:"total"`
	}
	_ = json.Unmarshal(nr.Data, &npage)
	if npage.Total != 1 {
		t.Fatalf("expected 1 promotion notification, got %d", npage.Total)
	}
	// Stats reflect full again.
	sr := do(t, h, "GET", "/api/courses/"+itoa(cID)+"/waitlist/stats", nil, "")
	var s struct {
		Remaining    int `json:"remaining"`
		WaitingCount int `json:"waiting_count"`
	}
	_ = json.Unmarshal(sr.Data, &s)
	if s.Remaining != 0 || s.WaitingCount != 0 {
		t.Fatalf("expected 0 remaining/waiting after expand+promote, got %+v", s)
	}
}

func TestUpdateCourse_ShrinkBelowEnrolled(t *testing.T) {
	h := newTestServer(t)
	instrID := do(t, h, "POST", "/api/instructors", map[string]any{"name": "张老师", "enabled": true}, "").idOf()
	cID := do(t, h, "POST", "/api/courses", map[string]any{
		"title": "Go入门", "instructor_id": instrID, "capacity": 2,
		"start_date": "2026-09-01", "end_date": "2026-09-30",
	}, "").idOf()
	for i := 0; i < 2; i++ {
		sid := do(t, h, "POST", "/api/students", map[string]any{"name": "学员"}, "").idOf()
		do(t, h, "POST", "/api/enrollments", map[string]any{"student_id": sid, "course_id": cID}, "")
	}
	// Shrink to 1 (below 2 enrolled) -> rejected as a conflict.
	r := do(t, h, "PUT", "/api/courses/"+itoa(cID), map[string]any{
		"title": "Go入门", "instructor_id": instrID, "capacity": 1,
		"start_date": "2026-09-01", "end_date": "2026-09-30",
	}, "")
	if r.Code != 1003 {
		t.Fatalf("expected conflict (1003) for shrink below enrolled, got %s", r.raw)
	}
	// Capacity unchanged (transaction rolled back).
	cr := do(t, h, "GET", "/api/courses/"+itoa(cID), nil, "")
	var c struct {
		Capacity int `json:"capacity"`
	}
	_ = json.Unmarshal(cr.Data, &c)
	if c.Capacity != 2 {
		t.Fatalf("expected capacity unchanged at 2, got %d", c.Capacity)
	}
}

func TestUpdateCourse_NoPromotionWhenArchived(t *testing.T) {
	h := newTestServer(t)
	cID, _, instrID := makeFullCourseWithInstr(t, h)
	waiter := do(t, h, "POST", "/api/students", map[string]any{"name": "候补甲"}, "").idOf()
	do(t, h, "POST", "/api/courses/"+itoa(cID)+"/waitlist", map[string]any{"student_id": waiter}, "")
	// Archive, then expand (preserving archived status) -> no promotion.
	do(t, h, "POST", "/api/courses/"+itoa(cID)+"/archive", nil, "alice")
	r := do(t, h, "PUT", "/api/courses/"+itoa(cID), map[string]any{
		"title": "Go入门", "instructor_id": instrID, "capacity": 2,
		"start_date": "2026-09-01", "end_date": "2026-09-30", "status": "archived",
	}, "alice")
	if r.Code != 0 {
		t.Fatalf("update archived course: %s", r.raw)
	}
	// Waiter NOT promoted.
	er := do(t, h, "GET", "/api/enrollments?course_id="+itoa(cID)+"&status=enrolled", nil, "")
	var after struct {
		Items []struct {
			StudentID int64 `json:"student_id"`
		} `json:"items"`
	}
	_ = json.Unmarshal(er.Data, &after)
	for _, e := range after.Items {
		if e.StudentID == waiter {
			t.Fatalf("waiter should NOT be promoted for archived course")
		}
	}
	// Stats: 1 remaining (cap 2 - 1 enrolled), 1 still waiting.
	sr := do(t, h, "GET", "/api/courses/"+itoa(cID)+"/waitlist/stats", nil, "")
	var s struct {
		Remaining    int `json:"remaining"`
		WaitingCount int `json:"waiting_count"`
	}
	_ = json.Unmarshal(sr.Data, &s)
	if s.Remaining != 1 || s.WaitingCount != 1 {
		t.Fatalf("expected 1 remaining and 1 waiting, got %+v", s)
	}
}
