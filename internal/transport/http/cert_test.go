package http

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// setupCertCourse creates an instructor + course + 1 enrolled student + 1
// completed session with normal attendance (=> eligible at the default 0.8
// threshold). Returns the course, session and student ids.
func setupCertCourse(t *testing.T, h http.Handler, absent bool) (courseID, sessionID, stID int64) {
	t.Helper()
	instrID := do(t, h, "POST", "/api/instructors", map[string]any{"name": "张老师", "enabled": true}, "alice").idOf()
	courseID = do(t, h, "POST", "/api/courses", map[string]any{
		"title": "Go语言入门", "instructor_id": instrID, "capacity": 20,
		"start_date": "2026-09-01", "end_date": "2026-09-30",
	}, "alice").idOf()
	stID = do(t, h, "POST", "/api/students", map[string]any{
		"name": "学员甲", "phone": "13900000001", "email": "jia@school.com",
	}, "alice").idOf()
	do(t, h, "POST", "/api/enrollments", map[string]any{"student_id": stID, "course_id": courseID}, "alice")
	sessionID = do(t, h, "POST", "/api/courses/"+itoa(courseID)+"/sessions", map[string]any{
		"title": "第一节", "start_time": "2026-09-10T09:00:00Z", "end_time": "2026-09-10T11:00:00Z",
	}, "alice").idOf()
	status := "normal"
	if absent {
		status = "absent"
	}
	do(t, h, "POST", "/api/sessions/"+itoa(sessionID)+"/attendance", map[string]any{
		"student_id": stID, "status": status,
	}, "device-1")
	do(t, h, "POST", "/api/sessions/"+itoa(sessionID)+"/complete", nil, "alice")
	return
}

func TestCert_GenerateAndDetail(t *testing.T) {
	h := newTestServer(t)
	courseID, _, stID := setupCertCourse(t, h, false)

	r := do(t, h, "POST", "/api/certificates", map[string]any{
		"student_id": stID, "course_id": courseID, "grade": "优秀",
	}, "alice")
	if r.Code != 0 || r.status != http.StatusCreated {
		t.Fatalf("expected created, got %s", r.raw)
	}
	var cert map[string]any
	_ = json.Unmarshal(r.Data, &cert)
	serial, _ := cert["serial_no"].(string)
	id, _ := cert["id"].(float64)
	if !strings.HasPrefix(serial, "CRT-") {
		t.Fatalf("bad serial: %v", serial)
	}
	if cert["status"] != "active" {
		t.Fatalf("bad status: %v", cert["status"])
	}

	// Detail query.
	r = do(t, h, "GET", "/api/certificates/"+itoa(int64(id)), nil, "")
	if r.Code != 0 {
		t.Fatalf("expected ok detail, got %s", r.raw)
	}
}

func TestCert_GenerateNotEligible(t *testing.T) {
	h := newTestServer(t)
	courseID, _, stID := setupCertCourse(t, h, true) // absent => 0% < 80%.

	r := do(t, h, "POST", "/api/certificates", map[string]any{
		"student_id": stID, "course_id": courseID,
	}, "alice")
	if r.Code != 1004 {
		t.Fatalf("expected business error (not eligible), got %s", r.raw)
	}
}

func TestCert_DuplicateGenerateConflict(t *testing.T) {
	h := newTestServer(t)
	courseID, _, stID := setupCertCourse(t, h, false)
	do(t, h, "POST", "/api/certificates", map[string]any{"student_id": stID, "course_id": courseID}, "alice")
	r := do(t, h, "POST", "/api/certificates", map[string]any{"student_id": stID, "course_id": courseID}, "alice")
	if r.Code != 1003 {
		t.Fatalf("expected duplicate conflict, got %s", r.raw)
	}
}

func TestCert_PublicVerifyHidesPrivateInfo(t *testing.T) {
	h := newTestServer(t)
	courseID, _, stID := setupCertCourse(t, h, false)
	r := do(t, h, "POST", "/api/certificates", map[string]any{"student_id": stID, "course_id": courseID, "grade": "优秀"}, "alice")
	var cert map[string]any
	_ = json.Unmarshal(r.Data, &cert)
	serial, _ := cert["serial_no"].(string)

	vr := do(t, h, "GET", "/api/certificates/verify/"+serial, nil, "")
	if vr.Code != 0 {
		t.Fatalf("expected ok verify, got %s", vr.raw)
	}
	var ver map[string]any
	_ = json.Unmarshal(vr.Data, &ver)
	if ver["status"] != "active" || ver["student_name"] != "学员甲" || ver["course_title"] != "Go语言入门" {
		t.Fatalf("bad verify payload: %s", vr.raw)
	}
	// Must NOT leak phone/email even though the student has them.
	if strings.Contains(vr.raw, "13900000001") || strings.Contains(vr.raw, "jia@school.com") {
		t.Fatalf("verify leaked private info: %s", vr.raw)
	}
}

func TestCert_VerifyUnknownSerial(t *testing.T) {
	h := newTestServer(t)
	r := do(t, h, "GET", "/api/certificates/verify/CRT-NOSUCHCERT0000", nil, "")
	if r.Code != 1002 {
		t.Fatalf("expected not-found, got %s", r.raw)
	}
}

func TestCert_RevokeRequiresReason(t *testing.T) {
	h := newTestServer(t)
	courseID, _, stID := setupCertCourse(t, h, false)
	id := do(t, h, "POST", "/api/certificates", map[string]any{"student_id": stID, "course_id": courseID}, "alice").idOf()

	r := do(t, h, "POST", "/api/certificates/"+itoa(id)+"/revoke", map[string]any{"reason": ""}, "bob")
	if r.Code != 1001 {
		t.Fatalf("expected validation error for missing reason, got %s", r.raw)
	}
}

func TestCert_RevokeThenReissue(t *testing.T) {
	h := newTestServer(t)
	courseID, _, stID := setupCertCourse(t, h, false)
	r := do(t, h, "POST", "/api/certificates", map[string]any{"student_id": stID, "course_id": courseID, "grade": "优秀"}, "alice")
	var cert1 map[string]any
	_ = json.Unmarshal(r.Data, &cert1)
	id1 := int64(cert1["id"].(float64))
	serial1, _ := cert1["serial_no"].(string)

	// Revoke with reason.
	if r := do(t, h, "POST", "/api/certificates/"+itoa(id1)+"/revoke", map[string]any{"reason": "成绩造假"}, "bob"); r.Code != 0 {
		t.Fatalf("expected ok revoke, got %s", r.raw)
	}
	// Verify shows revoked.
	vr := do(t, h, "GET", "/api/certificates/verify/"+serial1, nil, "")
	var ver map[string]any
	_ = json.Unmarshal(vr.Data, &ver)
	if ver["status"] != "revoked" {
		t.Fatalf("expected revoked status, got %s", vr.raw)
	}

	// Re-issue: eligible again (attendance unchanged) => new cert, different serial.
	r2 := do(t, h, "POST", "/api/certificates", map[string]any{"student_id": stID, "course_id": courseID, "grade": "合格"}, "alice")
	if r2.Code != 0 {
		t.Fatalf("expected ok re-issue, got %s", r2.raw)
	}
	var cert2 map[string]any
	_ = json.Unmarshal(r2.Data, &cert2)
	serial2, _ := cert2["serial_no"].(string)
	if serial2 == serial1 {
		t.Fatalf("re-issued serial must differ")
	}

	// Two records total: 1 revoked + 1 active.
	lr := do(t, h, "GET", "/api/certificates?course_id="+itoa(courseID), nil, "")
	var page struct {
		Total int64 `json:"total"`
	}
	_ = json.Unmarshal(lr.Data, &page)
	if page.Total != 2 {
		t.Fatalf("expected 2 total cert records, got %d", page.Total)
	}
}

func TestCert_BatchGenerate(t *testing.T) {
	h := newTestServer(t)
	instrID := do(t, h, "POST", "/api/instructors", map[string]any{"name": "张老师", "enabled": true}, "alice").idOf()
	courseID := do(t, h, "POST", "/api/courses", map[string]any{
		"title": "Go语言入门", "instructor_id": instrID, "capacity": 20,
		"start_date": "2026-09-01", "end_date": "2026-09-30",
	}, "alice").idOf()
	s1 := do(t, h, "POST", "/api/students", map[string]any{"name": "甲"}, "alice").idOf()
	s2 := do(t, h, "POST", "/api/students", map[string]any{"name": "乙"}, "alice").idOf()
	do(t, h, "POST", "/api/enrollments", map[string]any{"student_id": s1, "course_id": courseID}, "alice")
	do(t, h, "POST", "/api/enrollments", map[string]any{"student_id": s2, "course_id": courseID}, "alice")
	sessionID := do(t, h, "POST", "/api/courses/"+itoa(courseID)+"/sessions", map[string]any{
		"title": "第一节", "start_time": "2026-09-10T09:00:00Z", "end_time": "2026-09-10T11:00:00Z",
	}, "alice").idOf()
	do(t, h, "POST", "/api/sessions/"+itoa(sessionID)+"/attendance", map[string]any{"student_id": s1, "status": "normal"}, "d")
	do(t, h, "POST", "/api/sessions/"+itoa(sessionID)+"/attendance", map[string]any{"student_id": s2, "status": "normal"}, "d")
	do(t, h, "POST", "/api/sessions/"+itoa(sessionID)+"/complete", nil, "alice")

	r := do(t, h, "POST", "/api/courses/"+itoa(courseID)+"/certificates/batch", map[string]any{"grade": "合格"}, "alice")
	if r.Code != 0 {
		t.Fatalf("expected ok batch, got %s", r.raw)
	}
	var res struct {
		GeneratedCount int `json:"generated_count"`
		Skipped        int `json:"skipped"`
	}
	_ = json.Unmarshal(r.Data, &res)
	if res.GeneratedCount != 2 {
		t.Fatalf("expected 2 generated, got %+v", res)
	}
}

func TestCert_Stats(t *testing.T) {
	h := newTestServer(t)
	courseID, _, stID := setupCertCourse(t, h, false)
	do(t, h, "POST", "/api/certificates", map[string]any{"student_id": stID, "course_id": courseID}, "alice")

	r := do(t, h, "GET", "/api/stats/courses/"+itoa(courseID)+"/certificate-eligibility", nil, "")
	if r.Code != 0 {
		t.Fatalf("expected ok stats, got %s", r.raw)
	}
	var stats struct {
		Enrolled    int     `json:"enrolled"`
		Eligible    int     `json:"eligible"`
		NotEligible int     `json:"not_eligible"`
		Issued      int     `json:"issued"`
		Revoked     int     `json:"revoked"`
		Threshold   float64 `json:"threshold"`
	}
	_ = json.Unmarshal(r.Data, &stats)
	if stats.Enrolled != 1 || stats.Eligible != 1 || stats.Issued != 1 || stats.Threshold != 0.8 {
		t.Fatalf("bad stats: %+v", stats)
	}
}
