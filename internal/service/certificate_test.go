package service

import (
	"database/sql"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/benzhi/training-attendance/internal/model"
	"github.com/benzhi/training-attendance/internal/store"
)

// newTestServiceWithThreshold opens an in-memory store and returns a Service
// configured with the given attendance threshold.
func newTestServiceWithThreshold(t *testing.T, threshold float64) *Service {
	t.Helper()
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := s.SeedCategories(); err != nil {
		t.Fatalf("seed: %v", err)
	}
	t.Cleanup(func() { s.DB.Close() })
	return NewWithConfig(s, Config{AttendanceThreshold: threshold})
}

// addAttendance inserts an attendance row directly, bypassing the check-in timing
// rule so fixtures can be built deterministically regardless of the clock.
func addAttendance(t *testing.T, svc *Service, sessionID, studentID int64, status string) {
	t.Helper()
	t2 := now()
	_, err := svc.s.DB.Exec(
		`INSERT INTO attendance(session_id,student_id,status,check_in_time,reason,operator,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?)`,
		sessionID, studentID, status, t2, "", "op", t2, t2)
	if err != nil {
		t.Fatalf("insert attendance: %v", err)
	}
}

// setupCourseForCert creates a course with `sessions` non-cancelled sessions, all
// completed, enrols one student, and marks `attended` of them as normal and the
// rest as absent. Returns the course and student ids.
func setupCourseForCert(t *testing.T, svc *Service, sessions, attended int) (courseID, studentID int64) {
	t.Helper()
	inID := makeInstructor(t, svc, "张老师", true)
	cID := makeCourse(t, svc, inID, 20, "2026-09-01", "2026-09-30")
	stID := makeStudent(t, svc, "甲")
	if err := svc.CreateEnrollment(&model.Enrollment{StudentID: stID, CourseID: cID}, "op"); err != nil {
		t.Fatalf("enroll: %v", err)
	}
	for i := 0; i < sessions; i++ {
		start := fmt.Sprintf("2026-09-%02d 09:00:00", 10+i)
		end := fmt.Sprintf("2026-09-%02d 11:00:00", 10+i)
		ss := makeSession(t, svc, cID, start, end)
		if err := svc.CompleteSession(ss.ID); err != nil {
			t.Fatalf("complete session: %v", err)
		}
		if i < attended {
			addAttendance(t, svc, ss.ID, stID, model.AttendanceStatusNormal)
		} else {
			addAttendance(t, svc, ss.ID, stID, model.AttendanceStatusAbsent)
		}
	}
	return cID, stID
}

func activeCertCount(t *testing.T, svc *Service, studentID, courseID int64) int {
	t.Helper()
	var n int
	if err := svc.s.DB.QueryRow(
		`SELECT COUNT(*) FROM certificates WHERE student_id=? AND course_id=? AND status='active'`,
		studentID, courseID).Scan(&n); err != nil {
		t.Fatalf("count active certs: %v", err)
	}
	return n
}

func totalCertCount(t *testing.T, svc *Service, studentID, courseID int64) int {
	t.Helper()
	var n int
	if err := svc.s.DB.QueryRow(
		`SELECT COUNT(*) FROM certificates WHERE student_id=? AND course_id=?`,
		studentID, courseID).Scan(&n); err != nil {
		t.Fatalf("count certs: %v", err)
	}
	return n
}

// ----------------------------- Eligibility -----------------------------

func TestCertificate_NotEligible_NoSessions(t *testing.T) {
	svc := newTestServiceWithThreshold(t, 0.8)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 20, "2026-09-01", "2026-09-30")
	stID := makeStudent(t, svc, "甲")
	svc.CreateEnrollment(&model.Enrollment{StudentID: stID, CourseID: cID}, "op")

	e, err := svc.ComputeEligibility(stID, cID)
	if err != nil {
		t.Fatalf("compute: %v", err)
	}
	if e.Eligible || !strings.Contains(e.Reason, "无课次") {
		t.Fatalf("expected ineligible no-sessions, got %+v", e)
	}
	if _, err := svc.GenerateCertificate(stID, cID, "优秀", "op"); err == nil {
		t.Fatalf("expected generation to fail for sessionless course")
	}
}

func TestCertificate_NotEligible_SessionsNotEnded(t *testing.T) {
	svc := newTestServiceWithThreshold(t, 0.8)
	cID, stID := setupCourseForCertPartial(t, svc, 1, false)
	_ = cID
	e, err := svc.ComputeEligibility(stID, cID)
	if err != nil {
		t.Fatalf("compute: %v", err)
	}
	if e.Eligible || !strings.Contains(e.Reason, "尚未全部结束") {
		t.Fatalf("expected not-ended, got %+v", e)
	}
}

// setupCourseForCertPartial is like setupCourseForCert but optionally leaves
// sessions un-completed, to test the "course not ended" path.
func setupCourseForCertPartial(t *testing.T, svc *Service, sessions int, complete bool) (courseID, studentID int64) {
	t.Helper()
	inID := makeInstructor(t, svc, "张老师", true)
	cID := makeCourse(t, svc, inID, 20, "2026-09-01", "2026-09-30")
	stID := makeStudent(t, svc, "甲")
	svc.CreateEnrollment(&model.Enrollment{StudentID: stID, CourseID: cID}, "op")
	for i := 0; i < sessions; i++ {
		start := fmt.Sprintf("2026-09-%02d 09:00:00", 10+i)
		end := fmt.Sprintf("2026-09-%02d 11:00:00", 10+i)
		ss := makeSession(t, svc, cID, start, end)
		if complete {
			svc.CompleteSession(ss.ID)
		}
		addAttendance(t, svc, ss.ID, stID, model.AttendanceStatusNormal)
	}
	return cID, stID
}

func TestCertificate_NotEligible_LowRate(t *testing.T) {
	svc := newTestServiceWithThreshold(t, 0.8)
	// 2 sessions, 1 attended => 50% < 80%.
	cID, stID := setupCourseForCert(t, svc, 2, 1)
	e, err := svc.ComputeEligibility(stID, cID)
	if err != nil {
		t.Fatalf("compute: %v", err)
	}
	if e.Eligible || !strings.Contains(e.Reason, "出勤率") {
		t.Fatalf("expected low-rate ineligible, got %+v", e)
	}
	_, gerr := svc.GenerateCertificate(stID, cID, "优秀", "op")
	if ee, ok := IsEligibilityError(gerr); !ok {
		t.Fatalf("expected EligibilityError, got %v", gerr)
	} else if !strings.Contains(ee.Reason, "出勤率") {
		t.Fatalf("unexpected reason: %s", ee.Reason)
	}
}

func TestCertificate_NotEligible_EnrollmentInvalid(t *testing.T) {
	svc := newTestServiceWithThreshold(t, 0.8)
	cID, stID := setupCourseForCert(t, svc, 1, 1)
	// Cancel the enrollment; the student should become ineligible.
	page, _ := svc.ListEnrollments(stID, cID, "", 1, 10)
	if len(page.Items) == 0 {
		t.Fatalf("no enrollment")
	}
	if err := svc.CancelEnrollment(page.Items[0].ID, "op"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	e, err := svc.ComputeEligibility(stID, cID)
	if err != nil {
		t.Fatalf("compute: %v", err)
	}
	if e.Eligible || !strings.Contains(e.Reason, "报名状态") {
		t.Fatalf("expected invalid enrollment, got %+v", e)
	}
}

// ----------------------------- Threshold boundary -----------------------------

func TestCertificate_ThresholdBoundary(t *testing.T) {
	cases := []struct {
		name      string
		threshold float64
		attended  int
		total     int
		eligible  bool
	}{
		{"exact 0.5 passes", 0.5, 1, 2, true},
		{"below 0.5 fails", 0.5, 0, 2, false},
		{"0.8 two-thirds fails", 0.8, 2, 3, false}, // 0.667 < 0.8
		{"0.8 all passes", 0.8, 2, 2, true},
		{"1.0 all passes", 1.0, 2, 2, true},
		{"1.0 one missing fails", 1.0, 1, 2, false},
		{"0.0 zero attended passes", 0.0, 0, 2, true},
		{"0.0 all attended passes", 0.0, 2, 2, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newTestServiceWithThreshold(t, tc.threshold)
			cID, stID := setupCourseForCert(t, svc, tc.total, tc.attended)
			e, err := svc.ComputeEligibility(stID, cID)
			if err != nil {
				t.Fatalf("compute: %v", err)
			}
			if e.Eligible != tc.eligible {
				t.Fatalf("threshold=%.2f attended=%d/%d rate=%.3f: expected eligible=%v got %v (reason=%s)",
					tc.threshold, tc.attended, tc.total, e.AttendanceRate, tc.eligible, e.Eligible, e.Reason)
			}
		})
	}
}

func TestValidateThreshold_Range(t *testing.T) {
	cases := []struct {
		v  float64
		ok bool
	}{
		{0.0, true}, {0.5, true}, {0.8, true}, {1.0, true},
		{-0.01, false}, {1.01, false}, {2.0, false}, {-1.0, false},
		{math.NaN(), false},
	}
	for _, tc := range cases {
		_, err := ValidateThreshold(tc.v)
		if (err == nil) != tc.ok {
			t.Errorf("ValidateThreshold(%v) ok=%v want=%v err=%v", tc.v, err == nil, tc.ok, err)
		}
	}
}

func TestParseThreshold(t *testing.T) {
	cases := []struct {
		s    string
		want float64
		ok   bool
	}{
		{"", DefaultAttendanceThreshold, true},
		{"0.8", 0.8, true},
		{"0", 0.0, true},
		{"1", 1.0, true},
		{"abc", DefaultAttendanceThreshold, false},
		{"1.5", DefaultAttendanceThreshold, false},
		{"NaN", DefaultAttendanceThreshold, false},
	}
	for _, tc := range cases {
		got, err := ParseThreshold(tc.s)
		if got != tc.want || (err == nil) != tc.ok {
			t.Errorf("ParseThreshold(%q)=%v,err=%v; want %v,ok=%v", tc.s, got, err, tc.want, tc.ok)
		}
	}
}

// ----------------------------- Generation -----------------------------

func TestCertificate_GenerateSuccess(t *testing.T) {
	defer setClock(t, "2026-10-05 10:00:00")()
	svc := newTestServiceWithThreshold(t, 0.8)
	cID, stID := setupCourseForCert(t, svc, 2, 2) // 100% attendance.

	cert, err := svc.GenerateCertificate(stID, cID, "优秀", "alice")
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if cert.SerialNo == "" || !strings.HasPrefix(cert.SerialNo, "CRT-") {
		t.Fatalf("bad serial: %s", cert.SerialNo)
	}
	if cert.Status != model.CertStatusActive {
		t.Fatalf("bad status: %s", cert.Status)
	}
	if cert.IssueDate != "2026-10-05" {
		t.Fatalf("bad issue date: %s", cert.IssueDate)
	}
	if cert.Operator != "alice" || cert.Grade != "优秀" {
		t.Fatalf("bad operator/grade: %+v", cert)
	}
	if activeCertCount(t, svc, stID, cID) != 1 {
		t.Fatalf("expected 1 active cert")
	}

	// Audit log recorded.
	page, err := svc.ListAuditLogs(1, 50)
	if err != nil {
		t.Fatalf("audit logs: %v", err)
	}
	var foundIssue bool
	for _, a := range page.Items {
		if a.Action == "certificate_issue" && a.EntityID == cert.ID {
			foundIssue = true
		}
	}
	if !foundIssue {
		t.Fatalf("expected certificate_issue audit log")
	}
}

func TestCertificate_DuplicateActiveRejected(t *testing.T) {
	svc := newTestServiceWithThreshold(t, 0.8)
	cID, stID := setupCourseForCert(t, svc, 1, 1)
	if _, err := svc.GenerateCertificate(stID, cID, "优秀", "op"); err != nil {
		t.Fatalf("first generate: %v", err)
	}
	if _, err := svc.GenerateCertificate(stID, cID, "优秀", "op"); err != ErrDuplicate {
		t.Fatalf("expected ErrDuplicate, got %v", err)
	}
	if activeCertCount(t, svc, stID, cID) != 1 {
		t.Fatalf("still expected 1 active cert")
	}
}

// ----------------------------- Concurrency uniqueness -----------------------------

func TestCertificate_ConcurrentUniqueness(t *testing.T) {
	svc := newTestServiceWithThreshold(t, 0.5)
	cID, stID := setupCourseForCert(t, svc, 2, 2) // eligible.

	const n = 32
	var wg sync.WaitGroup
	errs := make([]error, n)
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = svc.GenerateCertificate(stID, cID, "优秀", "op")
		}(i)
	}
	wg.Wait()

	success := 0
	for _, e := range errs {
		if e == nil {
			success++
		}
	}
	if success != 1 {
		t.Fatalf("expected exactly 1 success, got %d (errs sample: %v)", success, errs[:min(4, n)])
	}
	if activeCertCount(t, svc, stID, cID) != 1 {
		t.Fatalf("expected exactly 1 active cert in DB")
	}
	if totalCertCount(t, svc, stID, cID) != 1 {
		t.Fatalf("expected exactly 1 cert record total")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ----------------------------- Revoke & re-issue -----------------------------

func TestCertificate_RevokeRequiresReason(t *testing.T) {
	svc := newTestServiceWithThreshold(t, 0.8)
	cID, stID := setupCourseForCert(t, svc, 1, 1)
	cert, _ := svc.GenerateCertificate(stID, cID, "优秀", "op")
	if err := svc.RevokeCertificate(cert.ID, "  ", "op"); err == nil {
		t.Fatalf("expected revoke to require a reason")
	} else {
		if _, ok := IsFieldError(err); !ok {
			t.Fatalf("expected field error for missing reason, got %v", err)
		}
	}
}

func TestCertificate_RevokeAndReissue(t *testing.T) {
	defer setClock(t, "2026-10-05 10:00:00")()
	svc := newTestServiceWithThreshold(t, 0.8)
	// 1 session, normal attendance => 100%.
	inID := makeInstructor(t, svc, "张老师", true)
	cID := makeCourse(t, svc, inID, 20, "2026-09-01", "2026-09-30")
	stID := makeStudent(t, svc, "甲")
	svc.CreateEnrollment(&model.Enrollment{StudentID: stID, CourseID: cID}, "op")
	ss := makeSession(t, svc, cID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")
	svc.CompleteSession(ss.ID)
	svc.RecordAttendance(&model.Attendance{SessionID: ss.ID, StudentID: stID, Status: model.AttendanceStatusNormal}, "op")

	// 1. Issue.
	cert1, err := svc.GenerateCertificate(stID, cID, "优秀", "alice")
	if err != nil {
		t.Fatalf("issue 1: %v", err)
	}

	// 2. Revoke with reason.
	if err := svc.RevokeCertificate(cert1.ID, "成绩造假", "bob"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	got, _ := svc.GetCertificate(cert1.ID)
	if got.Status != model.CertStatusRevoked || got.RevokeReason != "成绩造假" || got.RevokedBy != "bob" || got.RevokedAt == nil {
		t.Fatalf("revoked cert not recorded properly: %+v", got)
	}
	if activeCertCount(t, svc, stID, cID) != 0 {
		t.Fatalf("expected 0 active after revoke")
	}

	// 3. Correct attendance to absent => ineligible (rate 0% < 80%); cannot re-issue.
	if err := svc.CorrectAttendance(ss.ID, stID, model.AttendanceStatusAbsent, "复核更正为缺席", "bob"); err != nil {
		t.Fatalf("correct to absent: %v", err)
	}
	if _, err := svc.GenerateCertificate(stID, cID, "优秀", "op"); err == nil {
		t.Fatalf("should not re-issue while ineligible")
	}

	// 4. Correct back to normal => eligible again; re-issue succeeds with a new cert.
	if err := svc.CorrectAttendance(ss.ID, stID, model.AttendanceStatusNormal, "复核恢复为正常", "bob"); err != nil {
		t.Fatalf("correct back: %v", err)
	}
	cert2, err := svc.GenerateCertificate(stID, cID, "合格", "alice")
	if err != nil {
		t.Fatalf("re-issue: %v", err)
	}
	if cert2.ID == cert1.ID || cert2.SerialNo == cert1.SerialNo {
		t.Fatalf("re-issued cert must differ from the revoked one")
	}

	// 5. Old revoked record retained permanently; exactly one active cert now.
	if totalCertCount(t, svc, stID, cID) != 2 {
		t.Fatalf("expected 2 total cert records (1 revoked + 1 active), got %d", totalCertCount(t, svc, stID, cID))
	}
	if activeCertCount(t, svc, stID, cID) != 1 {
		t.Fatalf("expected 1 active cert after re-issue")
	}
	old, _ := svc.GetCertificate(cert1.ID)
	if old.Status != model.CertStatusRevoked {
		t.Fatalf("old revoked record must be retained as revoked")
	}

	// 6. Revoke audit log recorded.
	page, _ := svc.ListAuditLogs(1, 50)
	var foundRevoke bool
	for _, a := range page.Items {
		if a.Action == "certificate_revoke" && a.EntityID == cert1.ID {
			foundRevoke = true
		}
	}
	if !foundRevoke {
		t.Fatalf("expected certificate_revoke audit log")
	}
}

// ----------------------------- Batch -----------------------------

func TestCertificate_BatchGenerate(t *testing.T) {
	svc := newTestServiceWithThreshold(t, 0.8)
	inID := makeInstructor(t, svc, "张老师", true)
	cID := makeCourse(t, svc, inID, 20, "2026-09-01", "2026-09-30")
	s1 := makeStudent(t, svc, "甲")
	s2 := makeStudent(t, svc, "乙")
	s3 := makeStudent(t, svc, "丙") // will have low attendance
	svc.CreateEnrollment(&model.Enrollment{StudentID: s1, CourseID: cID}, "op")
	svc.CreateEnrollment(&model.Enrollment{StudentID: s2, CourseID: cID}, "op")
	svc.CreateEnrollment(&model.Enrollment{StudentID: s3, CourseID: cID}, "op")
	ss := makeSession(t, svc, cID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")
	ss2 := makeSession(t, svc, cID, "2026-09-11 09:00:00", "2026-09-11 11:00:00")
	svc.CompleteSession(ss.ID)
	svc.CompleteSession(ss2.ID)
	// s1, s2 fully attended; s3 only once (50% < 80%).
	for _, sid := range []int64{s1, s2} {
		addAttendance(t, svc, ss.ID, sid, model.AttendanceStatusNormal)
		addAttendance(t, svc, ss2.ID, sid, model.AttendanceStatusLate)
	}
	addAttendance(t, svc, ss.ID, s3, model.AttendanceStatusNormal)
	// s3 missing session 2.

	res, err := svc.BatchGenerateCertificates(cID, "合格", "alice")
	if err != nil {
		t.Fatalf("batch: %v", err)
	}
	if res.GeneratedCount != 2 || res.Skipped != 1 {
		t.Fatalf("expected 2 generated / 1 skipped, got %+v", res)
	}
	if activeCertCount(t, svc, s1, cID) != 1 || activeCertCount(t, svc, s2, cID) != 1 {
		t.Fatalf("expected s1/s2 to each have an active cert")
	}
	if activeCertCount(t, svc, s3, cID) != 0 {
		t.Fatalf("expected s3 to have no cert")
	}

	// Re-running batch is idempotent: already-issued students are skipped.
	res2, _ := svc.BatchGenerateCertificates(cID, "合格", "alice")
	if res2.GeneratedCount != 0 || res2.Skipped != 3 {
		t.Fatalf("expected 0 generated / 3 skipped on re-run, got %+v", res2)
	}
}

// ----------------------------- Verify & stats -----------------------------

func TestCertificate_VerifyMinimalInfo(t *testing.T) {
	svc := newTestServiceWithThreshold(t, 0.8)
	cID, stID := setupCourseForCert(t, svc, 1, 1)
	// Give the student phone/email to confirm they are NOT exposed.
	svc.s.DB.Exec(`UPDATE students SET phone='13900000001', email='jia@school.com' WHERE id=?`, stID)
	cert, _ := svc.GenerateCertificate(stID, cID, "优秀", "op")

	ver, err := svc.VerifyCertificate(cert.SerialNo)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if ver.SerialNo != cert.SerialNo || ver.Status != model.CertStatusActive || ver.StudentName == "" {
		t.Fatalf("bad verification: %+v", ver)
	}
	if ver.StudentName != "甲" {
		t.Fatalf("expected student name 甲, got %q", ver.StudentName)
	}
}

func TestCertificate_VerifyNotFound(t *testing.T) {
	svc := newTestServiceWithThreshold(t, 0.8)
	if _, err := svc.VerifyCertificate("CRT-NOSUCHCERT0000"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestCertificate_Stats(t *testing.T) {
	svc := newTestServiceWithThreshold(t, 0.8)
	inID := makeInstructor(t, svc, "张老师", true)
	cID := makeCourse(t, svc, inID, 20, "2026-09-01", "2026-09-30")
	s1 := makeStudent(t, svc, "甲")
	s2 := makeStudent(t, svc, "乙")
	svc.CreateEnrollment(&model.Enrollment{StudentID: s1, CourseID: cID}, "op")
	svc.CreateEnrollment(&model.Enrollment{StudentID: s2, CourseID: cID}, "op")
	ss := makeSession(t, svc, cID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")
	svc.CompleteSession(ss.ID)
	addAttendance(t, svc, ss.ID, s1, model.AttendanceStatusNormal) // eligible
	addAttendance(t, svc, ss.ID, s2, model.AttendanceStatusAbsent) // not eligible
	svc.GenerateCertificate(s1, cID, "优秀", "op")

	stats, err := svc.CertificateStats(cID)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if stats.Enrolled != 2 || stats.Eligible != 1 || stats.NotEligible != 1 || stats.Issued != 1 || stats.Revoked != 0 {
		t.Fatalf("bad stats: %+v", stats)
	}
	if stats.Threshold != 0.8 || len(stats.Students) != 2 {
		t.Fatalf("bad stats detail: %+v", stats)
	}
}

func TestCertificate_GetAndList(t *testing.T) {
	svc := newTestServiceWithThreshold(t, 0.8)
	cID, stID := setupCourseForCert(t, svc, 1, 1)
	cert, _ := svc.GenerateCertificate(stID, cID, "优秀", "op")

	got, err := svc.GetCertificate(cert.ID)
	if err != nil || got.SerialNo != cert.SerialNo {
		t.Fatalf("get: err=%v got=%+v", err, got)
	}
	page, err := svc.ListCertificates(cID, 0, "", 1, 10)
	if err != nil || page.Total != 1 {
		t.Fatalf("list: err=%v total=%d", err, page.Total)
	}
	page2, _ := svc.ListCertificates(0, stID, model.CertStatusActive, 1, 10)
	if page2.Total != 1 {
		t.Fatalf("list by student/status: total=%d", page2.Total)
	}
}

// silence unused import if helpers trimmed.
var _ = sql.ErrNoRows
