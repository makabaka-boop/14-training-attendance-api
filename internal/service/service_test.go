package service

import (
	"database/sql"
	"testing"
	"time"

	"github.com/benzhi/training-attendance/internal/model"
	"github.com/benzhi/training-attendance/internal/store"
)

// newTestService opens an in-memory SQLite store and returns a Service.
func newTestService(t *testing.T) *Service {
	t.Helper()
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := s.SeedCategories(); err != nil {
		t.Fatalf("seed: %v", err)
	}
	t.Cleanup(func() { s.DB.Close() })
	return New(s)
}

// setClock pins the package clock to a fixed instant for deterministic tests.
func setClock(t *testing.T, ts string) func() {
	t.Helper()
	fixed, err := time.Parse("2006-01-02 15:04:05", ts)
	if err != nil {
		t.Fatalf("parse clock %q: %v", ts, err)
	}
	prev := Clock
	Clock = func() time.Time { return fixed.UTC() }
	return func() { Clock = prev }
}

func parseTime(s string) time.Time {
	t, _ := time.Parse("2006-01-02 15:04:05", s)
	return t.UTC()
}

func makeInstructor(t *testing.T, svc *Service, name string, enabled bool) int64 {
	t.Helper()
	in := &model.Instructor{Name: name, Enabled: enabled}
	if err := svc.CreateInstructor(in); err != nil {
		t.Fatalf("create instructor: %v", err)
	}
	return in.ID
}

func makeStudent(t *testing.T, svc *Service, name string) int64 {
	t.Helper()
	st := &model.Student{Name: name}
	if err := svc.CreateStudent(st); err != nil {
		t.Fatalf("create student: %v", err)
	}
	return st.ID
}

func makeCourse(t *testing.T, svc *Service, instructorID int64, capacity int, start, end string) int64 {
	t.Helper()
	c := &model.Course{Title: "Go语言入门", InstructorID: instructorID, Capacity: capacity, StartDate: start, EndDate: end}
	if err := svc.CreateCourse(c); err != nil {
		t.Fatalf("create course: %v", err)
	}
	return c.ID
}

func makeSession(t *testing.T, svc *Service, courseID int64, start, end string) *model.Session {
	t.Helper()
	ss := &model.Session{CourseID: courseID, Title: "课次", StartTime: parseTime(start), EndTime: parseTime(end)}
	if err := svc.CreateSession(ss); err != nil {
		t.Fatalf("create session: %v", err)
	}
	return ss
}

// assertFieldErr fails if err is not a FieldError containing want.
func assertFieldErr(t *testing.T, err error, want string) {
	t.Helper()
	fe, ok := IsFieldError(err)
	if !ok {
		t.Fatalf("expected FieldError, got %v", err)
	}
	for _, v := range fe.Fields {
		if contains(v, want) {
			return
		}
	}
	t.Fatalf("expected field error containing %q, got %v", want, fe.Fields)
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || containsAt(s, sub))
}
func containsAt(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// ----------------------------- Course creation rules -----------------------------

func TestCreateCourse_Validation(t *testing.T) {
	svc := newTestService(t)
	inID := makeInstructor(t, svc, "张老师", true)
	cases := []struct {
		name string
		c    model.Course
		want string
	}{
		{"missing title", model.Course{Title: "", InstructorID: inID, Capacity: 10, StartDate: "2026-09-01", EndDate: "2026-09-30"}, "标题必填"},
		{"capacity too low", model.Course{Title: "C", InstructorID: inID, Capacity: 0, StartDate: "2026-09-01", EndDate: "2026-09-30"}, "人数上限"},
		{"capacity too high", model.Course{Title: "C", InstructorID: inID, Capacity: 201, StartDate: "2026-09-01", EndDate: "2026-09-30"}, "人数上限"},
		{"end before start", model.Course{Title: "C", InstructorID: inID, Capacity: 10, StartDate: "2026-09-30", EndDate: "2026-09-01"}, "开始日期不得晚于结束日期"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertFieldErr(t, svc.CreateCourse(&tc.c), tc.want) })
	}
}

func TestCreateCourse_InstructorMustBeEnabled(t *testing.T) {
	svc := newTestService(t)
	offID := makeInstructor(t, svc, "停用讲师", false)
	err := svc.CreateCourse(&model.Course{Title: "C", InstructorID: offID, Capacity: 10, StartDate: "2026-09-01", EndDate: "2026-09-30"})
	if err != ErrInstructorOff {
		t.Fatalf("expected ErrInstructorOff, got %v", err)
	}
}

// ----------------------------- Session overlap & range -----------------------------

func TestCreateSession_MustBeWithinCourseDates(t *testing.T) {
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 30, "2026-09-01", "2026-09-30")
	ss := &model.Session{CourseID: cID, Title: "第一节", StartTime: parseTime("2026-08-15 09:00:00"), EndTime: parseTime("2026-08-15 11:00:00")}
	assertFieldErr(t, svc.CreateSession(ss), "范围内")
}

func TestCreateSession_InstructorOverlapRejected(t *testing.T) {
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 30, "2026-09-01", "2026-09-30")
	makeSession(t, svc, cID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")
	// Overlapping session for the same instructor.
	ss := &model.Session{CourseID: cID, Title: "冲突", StartTime: parseTime("2026-09-10 10:30:00"), EndTime: parseTime("2026-09-10 12:00:00")}
	if err := svc.CreateSession(ss); err != ErrOverlap {
		t.Fatalf("expected ErrOverlap, got %v", err)
	}
	// Back-to-back (touching) session is allowed.
	makeSession(t, svc, cID, "2026-09-10 11:00:00", "2026-09-10 13:00:00")
}

func TestCreateSession_DifferentInstructorNoOverlap(t *testing.T) {
	svc := newTestService(t)
	c1 := makeCourse(t, svc, makeInstructor(t, svc, "甲", true), 30, "2026-09-01", "2026-09-30")
	c2 := makeCourse(t, svc, makeInstructor(t, svc, "乙", true), 30, "2026-09-01", "2026-09-30")
	for _, c := range []int64{c1, c2} {
		makeSession(t, svc, c, "2026-09-10 09:00:00", "2026-09-10 11:00:00")
	}
}

// ----------------------------- Enrollment rules -----------------------------

func TestEnrollment_FullAndDuplicate(t *testing.T) {
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	s1, s2 := makeStudent(t, svc, "甲"), makeStudent(t, svc, "乙")
	if err := svc.CreateEnrollment(&model.Enrollment{StudentID: s1, CourseID: cID}, "op"); err != nil {
		t.Fatalf("enroll s1: %v", err)
	}
	if err := svc.CreateEnrollment(&model.Enrollment{StudentID: s1, CourseID: cID}, "op"); err != ErrDuplicate {
		t.Fatalf("expected ErrDuplicate, got %v", err)
	}
	if err := svc.CreateEnrollment(&model.Enrollment{StudentID: s2, CourseID: cID}, "op"); err != ErrCourseFull {
		t.Fatalf("expected ErrCourseFull, got %v", err)
	}
}

func TestEnrollment_InvalidStudent(t *testing.T) {
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 10, "2026-09-01", "2026-09-30")
	if err := svc.CreateEnrollment(&model.Enrollment{StudentID: 999, CourseID: cID}, "op"); err != ErrStudentInvalid {
		t.Fatalf("expected ErrStudentInvalid, got %v", err)
	}
	st := &model.Student{Name: "停用", Status: model.StudentStatusInactive}
	svc.CreateStudent(st)
	if err := svc.CreateEnrollment(&model.Enrollment{StudentID: st.ID, CourseID: cID}, "op"); err != ErrStudentInvalid {
		t.Fatalf("expected ErrStudentInvalid for inactive, got %v", err)
	}
}

func TestCancelEnrollment_OnlyBeforeFirstSession(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 10, "2026-09-01", "2026-09-30")
	st := makeStudent(t, svc, "甲")
	makeSession(t, svc, cID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")

	e := &model.Enrollment{StudentID: st, CourseID: cID}
	if err := svc.CreateEnrollment(e, "op"); err != nil {
		t.Fatalf("enroll: %v", err)
	}
	if err := svc.CancelEnrollment(e.ID, "op"); err != nil {
		t.Fatalf("cancel before first session should succeed, got %v", err)
	}

	// Move the clock past the first session; a fresh enrollment cannot be cancelled.
	e2 := &model.Enrollment{StudentID: st, CourseID: cID}
	svc.CreateEnrollment(e2, "op")
	defer setClock(t, "2026-09-11 10:00:00")()
	if err := svc.CancelEnrollment(e2.ID, "op"); err != ErrCancelTooLate {
		t.Fatalf("expected ErrCancelTooLate, got %v", err)
	}
}

// ----------------------------- Attendance rules -----------------------------

func TestRecordAttendance_TooEarly(t *testing.T) {
	defer setClock(t, "2026-09-10 07:30:00")() // >1h before 09:00 start.
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 10, "2026-09-01", "2026-09-30")
	st := makeStudent(t, svc, "甲")
	svc.CreateEnrollment(&model.Enrollment{StudentID: st, CourseID: cID}, "op")
	ss := makeSession(t, svc, cID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")
	err := svc.RecordAttendance(&model.Attendance{SessionID: ss.ID, StudentID: st, Status: model.AttendanceStatusNormal}, "op")
	if err != ErrCheckInTooEarly {
		t.Fatalf("expected ErrCheckInTooEarly, got %v", err)
	}
}

func TestRecordAttendance_WithinOneHourOK(t *testing.T) {
	defer setClock(t, "2026-09-10 08:30:00")() // 30 min before start.
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 10, "2026-09-01", "2026-09-30")
	st := makeStudent(t, svc, "甲")
	svc.CreateEnrollment(&model.Enrollment{StudentID: st, CourseID: cID}, "op")
	ss := makeSession(t, svc, cID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")
	if err := svc.RecordAttendance(&model.Attendance{SessionID: ss.ID, StudentID: st, Status: model.AttendanceStatusNormal}, "op"); err != nil {
		t.Fatalf("expected ok, got %v", err)
	}
}

func TestRecordAttendance_DuplicateRejected(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 10, "2026-09-01", "2026-09-30")
	st := makeStudent(t, svc, "甲")
	svc.CreateEnrollment(&model.Enrollment{StudentID: st, CourseID: cID}, "op")
	ss := makeSession(t, svc, cID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")
	svc.RecordAttendance(&model.Attendance{SessionID: ss.ID, StudentID: st, Status: model.AttendanceStatusNormal}, "op")
	err := svc.RecordAttendance(&model.Attendance{SessionID: ss.ID, StudentID: st, Status: model.AttendanceStatusLate}, "op")
	if err != ErrDuplicate {
		t.Fatalf("expected ErrDuplicate, got %v", err)
	}
}

func TestCorrectAttendance_CompletedRequiresReason(t *testing.T) {
	defer setClock(t, "2026-09-10 09:05:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 10, "2026-09-01", "2026-09-30")
	st := makeStudent(t, svc, "甲")
	svc.CreateEnrollment(&model.Enrollment{StudentID: st, CourseID: cID}, "op")
	ss := makeSession(t, svc, cID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")
	svc.RecordAttendance(&model.Attendance{SessionID: ss.ID, StudentID: st, Status: model.AttendanceStatusNormal}, "op")
	svc.CompleteSession(ss.ID)

	if err := svc.CorrectAttendance(ss.ID, st, model.AttendanceStatusLate, "", "op"); err != ErrCorrectionNeed {
		t.Fatalf("expected ErrCorrectionNeed, got %v", err)
	}
	if err := svc.CorrectAttendance(ss.ID, st, model.AttendanceStatusLate, "学员迟到说明", "op"); err != nil {
		t.Fatalf("correct with reason: %v", err)
	}
	a, _ := svc.getAttendance(ss.ID, st)
	if a.Status != model.AttendanceStatusLate || a.Reason == "" {
		t.Fatalf("correction not applied: %+v", a)
	}
}

// ----------------------------- Batch absent -----------------------------

func TestBatchAbsent_MarksMissingStudentsInTransaction(t *testing.T) {
	defer setClock(t, "2026-10-01 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 10, "2026-09-01", "2026-09-30")
	s1, s2 := makeStudent(t, svc, "甲"), makeStudent(t, svc, "乙")
	svc.CreateEnrollment(&model.Enrollment{StudentID: s1, CourseID: cID}, "op")
	svc.CreateEnrollment(&model.Enrollment{StudentID: s2, CourseID: cID}, "op")
	ss := makeSession(t, svc, cID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")

	defer setClock(t, "2026-09-10 09:05:00")()
	svc.RecordAttendance(&model.Attendance{SessionID: ss.ID, StudentID: s1, Status: model.AttendanceStatusNormal}, "op")
	defer setClock(t, "2026-10-01 10:00:00")()

	n, err := svc.BatchAbsent(cID, "op")
	if err != nil || n != 1 {
		t.Fatalf("expected 1 marked absent, got %d err=%v", n, err)
	}
	if n2, _ := svc.BatchAbsent(cID, "op"); n2 != 0 {
		t.Fatalf("expected 0 on re-run (no duplicates), got %d", n2)
	}
	a, err := svc.getAttendance(ss.ID, s2)
	if err != nil || a.Status != model.AttendanceStatusAbsent {
		t.Fatalf("expected s2 absent, got %+v err=%v", a, err)
	}
}

func TestBatchAbsent_CourseNotEnded(t *testing.T) {
	defer setClock(t, "2026-09-15 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 10, "2026-09-01", "2026-09-30")
	if _, err := svc.BatchAbsent(cID, "op"); err != ErrNotEnded {
		t.Fatalf("expected ErrNotEnded, got %v", err)
	}
}

// ----------------------------- Date range validation -----------------------------

func TestValidateDateRange(t *testing.T) {
	cases := []struct{ a, b string; ok bool }{
		{"", "", true},
		{"2026-09-01", "", false},
		{"", "2026-09-01", false},
		{"2026-09-30", "2026-09-01", false},
		{"2026-09-01", "bad", false},
		{"2026-09-01", "2026-09-30", true},
	}
	for _, tc := range cases {
		if err := validateDateRange(tc.a, tc.b); (err == nil) != tc.ok {
			t.Errorf("validateDateRange(%q,%q) ok=%v want=%v", tc.a, tc.b, err == nil, tc.ok)
		}
	}
}

func TestListCourses_DateRangeIncomplete(t *testing.T) {
	svc := newTestService(t)
	if _, err := svc.ListCourses(CourseFilter{StartDate: "2026-09-01"}, 1, 10); err != ErrBadDateRange {
		t.Fatalf("expected ErrBadDateRange, got %v", err)
	}
}

// ----------------------------- Date filtering (RFC3339 storage) -----------------------------

func TestInstructorHours_DateRange(t *testing.T) {
	svc := newTestService(t)
	inID := makeInstructor(t, svc, "张老师", true)
	cID := makeCourse(t, svc, inID, 30, "2026-07-01", "2026-07-31")
	makeSession(t, svc, cID, "2026-07-10 09:00:00", "2026-07-10 11:00:00")
	makeSession(t, svc, cID, "2026-07-11 09:00:00", "2026-07-11 11:00:00")
	r, err := svc.InstructorHours(inID, "2026-07-01", "2026-07-31")
	if err != nil || r.SessionCount != 2 || r.TotalHours != 4 {
		t.Fatalf("expected 2 sessions / 4h, got %+v err=%v", r, err)
	}
}

// ----------------------------- Soft delete preserves history -----------------------------

func TestSoftDelete_StudentHiddenButHistoryKept(t *testing.T) {
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 10, "2026-09-01", "2026-09-30")
	st := makeStudent(t, svc, "甲")
	svc.CreateEnrollment(&model.Enrollment{StudentID: st, CourseID: cID}, "op")

	if err := svc.DeleteStudent(st); err != nil {
		t.Fatalf("delete student: %v", err)
	}
	if _, err := svc.GetStudent(st); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after soft delete, got %v", err)
	}
	page, err := svc.ListEnrollments(st, cID, "", 1, 10)
	if err != nil || page.Total != 1 {
		t.Fatalf("historical enrollment should persist: total=%d err=%v", page.Total, err)
	}
}

func TestSoftDelete_CourseHiddenButHistoryKept(t *testing.T) {
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 10, "2026-09-01", "2026-09-30")
	st := makeStudent(t, svc, "甲")
	svc.CreateEnrollment(&model.Enrollment{StudentID: st, CourseID: cID}, "op")

	if err := svc.DeleteCourse(cID); err != nil {
		t.Fatalf("delete course: %v", err)
	}
	if _, err := svc.GetCourse(cID); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after soft delete, got %v", err)
	}
	if page, _ := svc.ListEnrollments(st, cID, "", 1, 10); page.Total != 1 {
		t.Fatalf("enrollment should persist after course soft delete, got %d", page.Total)
	}
}

// silence unused import if helpers are trimmed in future.
var _ = sql.ErrNoRows
