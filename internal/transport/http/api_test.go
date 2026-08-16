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
