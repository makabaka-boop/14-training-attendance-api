package service

import (
	"database/sql"
	"runtime"
	"sync"
	"testing"

	"github.com/benzhi/training-attendance/internal/model"
)

// fillCourse enrolls `capacity` students so the course is exactly full.
func fillCourse(t *testing.T, svc *Service, cID int64, capacity int) []int64 {
	t.Helper()
	ids := make([]int64, 0, capacity)
	for i := 0; i < capacity; i++ {
		sid := makeStudent(t, svc, "学员")
		if err := svc.CreateEnrollment(&model.Enrollment{StudentID: sid, CourseID: cID}, "op"); err != nil {
			t.Fatalf("fill enroll %d: %v", i, err)
		}
		ids = append(ids, sid)
	}
	return ids
}

// ----------------------------- Join rules -----------------------------

func TestJoinWaitlist_OnlyWhenFull(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	st := makeStudent(t, svc, "甲")
	// Not full yet -> cannot join waitlist.
	if err := svc.JoinWaitlist(&model.WaitlistEntry{StudentID: st, CourseID: cID}, "op"); err != ErrWaitlistFull {
		t.Fatalf("expected ErrWaitlistFull, got %v", err)
	}
	// Fill the course, then waitlist should succeed.
	fillCourse(t, svc, cID, 1)
	w := &model.WaitlistEntry{StudentID: st, CourseID: cID}
	if err := svc.JoinWaitlist(w, "op"); err != nil {
		t.Fatalf("join waitlist: %v", err)
	}
	if w.Position != 1 || w.Status != model.WaitlistStatusWaiting {
		t.Fatalf("unexpected entry: %+v", w)
	}
}

func TestJoinWaitlist_NoActiveEnrollment(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	st := makeStudent(t, svc, "甲")
	svc.CreateEnrollment(&model.Enrollment{StudentID: st, CourseID: cID}, "op") // fills course
	if err := svc.JoinWaitlist(&model.WaitlistEntry{StudentID: st, CourseID: cID}, "op"); err != ErrHasEnrollment {
		t.Fatalf("expected ErrHasEnrollment, got %v", err)
	}
}

func TestJoinWaitlist_NoDuplicate(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	s1, s2 := makeStudent(t, svc, "甲"), makeStudent(t, svc, "乙")
	if err := svc.JoinWaitlist(&model.WaitlistEntry{StudentID: s1, CourseID: cID}, "op"); err != nil {
		t.Fatalf("join s1: %v", err)
	}
	if err := svc.JoinWaitlist(&model.WaitlistEntry{StudentID: s1, CourseID: cID}, "op"); err != ErrDuplicate {
		t.Fatalf("expected ErrDuplicate for s1 again, got %v", err)
	}
	// s2 joins at position 2.
	w2 := &model.WaitlistEntry{StudentID: s2, CourseID: cID}
	if err := svc.JoinWaitlist(w2, "op"); err != nil || w2.Position != 2 {
		t.Fatalf("join s2: err=%v pos=%d", err, w2.Position)
	}
}

func TestJoinWaitlist_RejoinAfterLeave(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	st := makeStudent(t, svc, "甲")
	svc.JoinWaitlist(&model.WaitlistEntry{StudentID: st, CourseID: cID}, "op")
	if err := svc.LeaveWaitlist(st, cID, "op"); err != nil {
		t.Fatalf("leave: %v", err)
	}
	// Re-joining is allowed because the previous entry is now cancelled.
	if err := svc.JoinWaitlist(&model.WaitlistEntry{StudentID: st, CourseID: cID}, "op"); err != nil {
		t.Fatalf("rejoin after leave: %v", err)
	}
}

func TestJoinWaitlist_InvalidStudent(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	if err := svc.JoinWaitlist(&model.WaitlistEntry{StudentID: 999, CourseID: cID}, "op"); err != ErrStudentInvalid {
		t.Fatalf("expected ErrStudentInvalid, got %v", err)
	}
}

func TestJoinWaitlist_ArchivedCourse(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	svc.ArchiveCourse(cID)
	st := makeStudent(t, svc, "甲")
	if err := svc.JoinWaitlist(&model.WaitlistEntry{StudentID: st, CourseID: cID}, "op"); err == nil {
		t.Fatalf("expected error joining archived course")
	}
}

// ----------------------------- Leave / list / reorder -----------------------------

func TestLeaveWaitlist_NotWaiting(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	st := makeStudent(t, svc, "甲")
	if err := svc.LeaveWaitlist(st, cID, "op"); err != ErrNotWaiting {
		t.Fatalf("expected ErrNotWaiting, got %v", err)
	}
}

func TestListWaitlist_OrderedByPosition(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	a, b, c := makeStudent(t, svc, "甲"), makeStudent(t, svc, "乙"), makeStudent(t, svc, "丙")
	for _, s := range []int64{a, b, c} {
		svc.JoinWaitlist(&model.WaitlistEntry{StudentID: s, CourseID: cID}, "op")
	}
	page, err := svc.ListWaitlist(cID, "", 1, 10)
	if err != nil || page.Total != 3 || len(page.Items) != 3 {
		t.Fatalf("list: total=%d items=%d err=%v", page.Total, len(page.Items), err)
	}
	want := []int64{a, b, c}
	for i, w := range want {
		if page.Items[i].StudentID != w || page.Items[i].Position != i+1 {
			t.Fatalf("pos %d: want student=%d pos=%d, got %+v", i, w, i+1, page.Items[i])
		}
	}
}

func TestListWaitlist_Pagination(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	for i := 0; i < 5; i++ {
		svc.JoinWaitlist(&model.WaitlistEntry{StudentID: makeStudent(t, svc, "甲"), CourseID: cID}, "op")
	}
	p1, _ := svc.ListWaitlist(cID, "", 1, 2)
	if p1.Total != 5 || len(p1.Items) != 2 || p1.Page != 1 || p1.Size != 2 {
		t.Fatalf("page1: total=%d items=%d page=%d size=%d", p1.Total, len(p1.Items), p1.Page, p1.Size)
	}
	p3, _ := svc.ListWaitlist(cID, "", 3, 2)
	if len(p3.Items) != 1 {
		t.Fatalf("page3: expected 1 item, got %d", len(p3.Items))
	}
}

func TestReorderWaitlist(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	a, b, c := makeStudent(t, svc, "甲"), makeStudent(t, svc, "乙"), makeStudent(t, svc, "丙")
	for _, s := range []int64{a, b, c} {
		w := &model.WaitlistEntry{StudentID: s, CourseID: cID}
		svc.JoinWaitlist(w, "op")
	}
	// Fetch ids, then reverse the order.
	page, _ := svc.ListWaitlist(cID, "", 1, 10)
	ids := []int64{page.Items[2].ID, page.Items[0].ID, page.Items[1].ID}
	if err := svc.ReorderWaitlist(cID, ids, "admin"); err != nil {
		t.Fatalf("reorder: %v", err)
	}
	page, _ = svc.ListWaitlist(cID, "", 1, 10)
	if page.Items[0].StudentID != c || page.Items[1].StudentID != a || page.Items[2].StudentID != b {
		t.Fatalf("reorder not applied: %+v", page.Items)
	}
}

func TestReorderWaitlist_MismatchRejected(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	a, b := makeStudent(t, svc, "甲"), makeStudent(t, svc, "乙")
	svc.JoinWaitlist(&model.WaitlistEntry{StudentID: a, CourseID: cID}, "op")
	svc.JoinWaitlist(&model.WaitlistEntry{StudentID: b, CourseID: cID}, "op")
	page, _ := svc.ListWaitlist(cID, "", 1, 10)
	// Only one id provided while two are waiting.
	if err := svc.ReorderWaitlist(cID, []int64{page.Items[0].ID}, "admin"); err != ErrReorderInvalid {
		t.Fatalf("expected ErrReorderInvalid, got %v", err)
	}
	// Duplicate ids rejected.
	if err := svc.ReorderWaitlist(cID, []int64{page.Items[0].ID, page.Items[0].ID}, "admin"); err != ErrReorderInvalid {
		t.Fatalf("expected ErrReorderInvalid for dup, got %v", err)
	}
}

// ----------------------------- Stats -----------------------------

func TestWaitlistStats(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 2, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 2) // full
	st := makeStudent(t, svc, "甲")
	svc.JoinWaitlist(&model.WaitlistEntry{StudentID: st, CourseID: cID}, "op")
	r, err := svc.WaitlistStats(cID)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if r.Capacity != 2 || r.Enrolled != 2 || r.Remaining != 0 || r.WaitingCount != 1 || r.NextInLine == nil || *r.NextInLine != st {
		t.Fatalf("unexpected stats: %+v", r)
	}
}

// ----------------------------- Auto-promotion on cancel -----------------------------

func TestCancelEnrollment_PromotesHead(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	enrolled := fillCourse(t, svc, cID, 1)[0]
	waiter := makeStudent(t, svc, "候补甲")
	svc.JoinWaitlist(&model.WaitlistEntry{StudentID: waiter, CourseID: cID}, "op")

	// Find the enrollment to cancel.
	epage, _ := svc.ListEnrollments(enrolled, cID, "", 1, 10)
	eID := epage.Items[0].ID
	if err := svc.CancelEnrollment(eID, "op"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	// Waiter should now be formally enrolled.
	if err := svc.assertEnrolled(waiter, cID); err != nil {
		t.Fatalf("waiter not promoted: %v", err)
	}
	// Remaining seats stayed 0 (one freed, one promoted).
	rem, _ := svc.remainingSeats(cID)
	if rem != 0 {
		t.Fatalf("expected 0 remaining after promotion, got %d", rem)
	}
	// The promoted waitlist entry is no longer waiting.
	wpage, _ := svc.ListWaitlist(cID, model.WaitlistStatusWaiting, 1, 10)
	if wpage.Total != 0 {
		t.Fatalf("expected 0 waiting after promotion, got %d", wpage.Total)
	}
	// Notification + audit log written.
	np, _ := svc.ListNotifications(waiter, cID, 1, 10)
	if np.Total != 1 {
		t.Fatalf("expected 1 notification, got %d", np.Total)
	}
	ap, _ := svc.ListAuditLogs(1, 50)
	var sawPromote bool
	for _, a := range ap.Items {
		if a.Action == "waitlist_promote" {
			sawPromote = true
		}
	}
	if !sawPromote {
		t.Fatalf("expected waitlist_promote audit log, got %+v", ap.Items)
	}
}

func TestCancelEnrollment_NoPromotionWhenNoWaitlist(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 2, "2026-09-01", "2026-09-30")
	enrolled := fillCourse(t, svc, cID, 2)[0]
	// Drop one student's enrollment manually via cancel; course is now 1/2 full,
	// no waitlist exists, so nothing should be promoted and a seat frees up.
	epage, _ := svc.ListEnrollments(enrolled, cID, "", 1, 10)
	if err := svc.CancelEnrollment(epage.Items[0].ID, "op"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	rem, _ := svc.remainingSeats(cID)
	if rem != 1 {
		t.Fatalf("expected 1 remaining (no waitlist to promote), got %d", rem)
	}
}

func TestCancelEnrollment_NoPromotionAfterFirstSessionStarted(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	enrolled := fillCourse(t, svc, cID, 1)[0]
	waiter := makeStudent(t, svc, "候补甲")
	svc.JoinWaitlist(&model.WaitlistEntry{StudentID: waiter, CourseID: cID}, "op")
	// First session starts 9/10; move clock past it.
	makeSession(t, svc, cID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")
	defer setClock(t, "2026-09-11 10:00:00")()
	epage, _ := svc.ListEnrollments(enrolled, cID, "", 1, 10)
	// Cancel must be blocked entirely once the first session started.
	if err := svc.CancelEnrollment(epage.Items[0].ID, "op"); err != ErrCancelTooLate {
		t.Fatalf("expected ErrCancelTooLate, got %v", err)
	}
}

func TestCancelEnrollment_NoPromotionWhenArchived(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	enrolled := fillCourse(t, svc, cID, 1)[0]
	waiter := makeStudent(t, svc, "候补甲")
	svc.JoinWaitlist(&model.WaitlistEntry{StudentID: waiter, CourseID: cID}, "op")
	svc.ArchiveCourse(cID)
	// Cancellation itself is still allowed (no sessions scheduled, before first),
	// but promotion must NOT run because the course is archived.
	epage, _ := svc.ListEnrollments(enrolled, cID, "", 1, 10)
	if err := svc.CancelEnrollment(epage.Items[0].ID, "op"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if err := svc.assertEnrolled(waiter, cID); err == nil {
		t.Fatalf("waiter should NOT be promoted for archived course")
	}
	rem, _ := svc.remainingSeats(cID)
	if rem != 1 {
		t.Fatalf("expected 1 remaining after cancel of archived course, got %d", rem)
	}
}

// ----------------------------- Concurrency -----------------------------
//
// The store serialises writes (MaxOpenConns=1), so concurrent callers cannot
// race at the SQL level. This test still exercises many goroutines to confirm
// no duplicate active waitlist entries and no oversell on promotion survive
// under contention.

func TestJoinWaitlist_ConcurrentNoDuplicate(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	st := makeStudent(t, svc, "甲")

	var wg sync.WaitGroup
	errs := make([]error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = svc.JoinWaitlist(&model.WaitlistEntry{StudentID: st, CourseID: cID}, "op")
		}(i)
	}
	wg.Wait()

	ok := 0
	for _, e := range errs {
		if e == nil {
			ok++
		} else if e != ErrDuplicate {
			t.Fatalf("unexpected error: %v", e)
		}
	}
	if ok != 1 {
		t.Fatalf("expected exactly 1 successful join, got %d", ok)
	}
	page, _ := svc.ListWaitlist(cID, model.WaitlistStatusWaiting, 1, 10)
	if page.Total != 1 {
		t.Fatalf("expected 1 waiting entry, got %d", page.Total)
	}
}

func TestCancelEnrollment_ConcurrentNoOversell(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	// Capacity 1: one enrolled student, several waiters. Cancel once, expect
	// exactly one promotion and no oversell.
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	enrolled := fillCourse(t, svc, cID, 1)[0]
	for i := 0; i < 5; i++ {
		svc.JoinWaitlist(&model.WaitlistEntry{StudentID: makeStudent(t, svc, "候补"), CourseID: cID}, "op")
	}
	epage, _ := svc.ListEnrollments(enrolled, cID, "", 1, 10)
	eID := epage.Items[0].ID

	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = svc.CancelEnrollment(eID, "op")
		}(i)
	}
	wg.Wait()

	ok := 0
	for _, e := range errs {
		if e == nil {
			ok++
		} else if e != ErrDuplicate {
			t.Fatalf("unexpected error: %v", e)
		}
	}
	if ok != 1 {
		t.Fatalf("expected exactly 1 successful cancel, got %d", ok)
	}
	// Exactly one enrolled student remains (the promoted head).
	rem, _ := svc.remainingSeats(cID)
	if rem != 0 {
		t.Fatalf("expected 0 remaining (no oversell), got %d", rem)
	}
	// Exactly one promotion notification.
	np, _ := svc.ListNotifications(0, cID, 1, 50)
	if np.Total != 1 {
		t.Fatalf("expected 1 promotion notification, got %d", np.Total)
	}
}

// ----------------------------- Capacity update promotion -----------------------------

// setCapacity fetches the course, applies the new capacity and updates it,
// preserving the other fields. Returns the update error.
func setCapacity(t *testing.T, svc *Service, cID int64, capacity int, operator string) error {
	t.Helper()
	c, err := svc.GetCourse(cID)
	if err != nil {
		t.Fatalf("get course for capacity update: %v", err)
	}
	c.Capacity = capacity
	return svc.UpdateCourse(c, operator)
}

// auditHasAction reports whether an audit log entry with the given action exists.
func auditHasAction(t *testing.T, svc *Service, action string) bool {
	t.Helper()
	page, err := svc.ListAuditLogs(1, 200)
	if err != nil {
		t.Fatalf("list audit logs: %v", err)
	}
	for _, a := range page.Items {
		if a.Action == action {
			return true
		}
	}
	return false
}

func TestUpdateCourse_ExpandPromotesBatch(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 2, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 2)
	w1 := makeStudent(t, svc, "候补甲")
	w2 := makeStudent(t, svc, "候补乙")
	w3 := makeStudent(t, svc, "候补丙")
	for _, s := range []int64{w1, w2, w3} {
		if err := svc.JoinWaitlist(&model.WaitlistEntry{StudentID: s, CourseID: cID}, "op"); err != nil {
			t.Fatalf("join %d: %v", s, err)
		}
	}
	// Expand 2 -> 4: two free seats, so the two head waiters are promoted.
	if err := setCapacity(t, svc, cID, 4, "admin"); err != nil {
		t.Fatalf("expand: %v", err)
	}
	if err := svc.assertEnrolled(w1, cID); err != nil {
		t.Fatalf("w1 not promoted: %v", err)
	}
	if err := svc.assertEnrolled(w2, cID); err != nil {
		t.Fatalf("w2 not promoted: %v", err)
	}
	if err := svc.assertEnrolled(w3, cID); err == nil {
		t.Fatalf("w3 should NOT be promoted (only 2 seats freed)")
	}
	n, _ := svc.enrolledCount(cID)
	if n != 4 {
		t.Fatalf("expected 4 enrolled, got %d", n)
	}
	rem, _ := svc.remainingSeats(cID)
	if rem != 0 {
		t.Fatalf("expected 0 remaining, got %d", rem)
	}
	wp, _ := svc.ListWaitlist(cID, model.WaitlistStatusWaiting, 1, 10)
	if wp.Total != 1 || wp.Items[0].StudentID != w3 {
		t.Fatalf("expected only w3 still waiting, got %+v", wp.Items)
	}
	np, _ := svc.ListNotifications(0, cID, 1, 50)
	if np.Total != 2 {
		t.Fatalf("expected 2 promotion notifications, got %d", np.Total)
	}
}

func TestUpdateCourse_ExpandWritesNotificationAndAudit(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	w1 := makeStudent(t, svc, "候补甲")
	svc.JoinWaitlist(&model.WaitlistEntry{StudentID: w1, CourseID: cID}, "op")

	if err := setCapacity(t, svc, cID, 2, "admin"); err != nil {
		t.Fatalf("expand: %v", err)
	}
	if err := svc.assertEnrolled(w1, cID); err != nil {
		t.Fatalf("w1 not promoted: %v", err)
	}
	np, _ := svc.ListNotifications(w1, cID, 1, 50)
	if np.Total != 1 {
		t.Fatalf("expected 1 promotion notification for w1, got %d", np.Total)
	}
	if !auditHasAction(t, svc, "waitlist_promote") {
		t.Fatalf("expected waitlist_promote audit log")
	}
}

func TestUpdateCourse_ExpandNoPromotionWhenArchived(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	w1 := makeStudent(t, svc, "候补甲")
	svc.JoinWaitlist(&model.WaitlistEntry{StudentID: w1, CourseID: cID}, "op")
	if err := svc.ArchiveCourse(cID); err != nil {
		t.Fatalf("archive: %v", err)
	}
	// Expanding an archived course must not auto-promote.
	if err := setCapacity(t, svc, cID, 2, "admin"); err != nil {
		t.Fatalf("expand archived: %v", err)
	}
	if err := svc.assertEnrolled(w1, cID); err == nil {
		t.Fatalf("w1 should NOT be promoted for archived course")
	}
	rem, _ := svc.remainingSeats(cID)
	if rem != 1 {
		t.Fatalf("expected 1 remaining after expand of archived course, got %d", rem)
	}
	wp, _ := svc.ListWaitlist(cID, model.WaitlistStatusWaiting, 1, 10)
	if wp.Total != 1 {
		t.Fatalf("expected 1 still waiting, got %d", wp.Total)
	}
}

func TestUpdateCourse_ExpandNoPromotionAfterFirstSession(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	w1 := makeStudent(t, svc, "候补甲")
	svc.JoinWaitlist(&model.WaitlistEntry{StudentID: w1, CourseID: cID}, "op")
	makeSession(t, svc, cID, "2026-09-10 09:00:00", "2026-09-10 11:00:00")
	// Move the clock past the first session; expanding must not promote.
	defer setClock(t, "2026-09-11 10:00:00")()
	if err := setCapacity(t, svc, cID, 2, "admin"); err != nil {
		t.Fatalf("expand after first session: %v", err)
	}
	if err := svc.assertEnrolled(w1, cID); err == nil {
		t.Fatalf("w1 should NOT be promoted after first session started")
	}
	rem, _ := svc.remainingSeats(cID)
	if rem != 1 {
		t.Fatalf("expected 1 remaining after expand, got %d", rem)
	}
	wp, _ := svc.ListWaitlist(cID, model.WaitlistStatusWaiting, 1, 10)
	if wp.Total != 1 {
		t.Fatalf("expected 1 still waiting, got %d", wp.Total)
	}
}

func TestUpdateCourse_ShrinkBelowEnrolledRejected(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 2, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 2) // 2 enrolled
	// Shrinking to 1 (below 2 active enrollments) must be rejected.
	if err := setCapacity(t, svc, cID, 1, "admin"); err != ErrCapacityTooSmall {
		t.Fatalf("expected ErrCapacityTooSmall, got %v", err)
	}
	// Capacity unchanged (transaction rolled back).
	c, _ := svc.GetCourse(cID)
	if c.Capacity != 2 {
		t.Fatalf("expected capacity unchanged at 2, got %d", c.Capacity)
	}
	// Shrinking to exactly the enrolled count is allowed.
	if err := setCapacity(t, svc, cID, 2, "admin"); err != nil {
		t.Fatalf("shrink to enrolled count should succeed, got %v", err)
	}
}

func TestUpdateCourse_ShrinkDoesNotPromote(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 3, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 3)
	w1 := makeStudent(t, svc, "候补甲")
	svc.JoinWaitlist(&model.WaitlistEntry{StudentID: w1, CourseID: cID}, "op")
	// A shrink (3 -> 3, no change) must never trigger promotion.
	if err := setCapacity(t, svc, cID, 3, "admin"); err != nil {
		t.Fatalf("no-op update: %v", err)
	}
	if err := svc.assertEnrolled(w1, cID); err == nil {
		t.Fatalf("w1 should not be promoted on a non-increase update")
	}
}

// ----------------------------- Enrollment vs waitlist conflict -----------------------------

func TestCreateEnrollment_RejectsWaitlistedStudent(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	w1 := makeStudent(t, svc, "候补甲")
	svc.JoinWaitlist(&model.WaitlistEntry{StudentID: w1, CourseID: cID}, "op")
	// A waitlisted student cannot enroll directly (queue fairness + invariant:
	// cannot hold both an active enrollment and a waiting entry).
	if err := svc.CreateEnrollment(&model.Enrollment{StudentID: w1, CourseID: cID}, "op"); err != ErrHasWaitlist {
		t.Fatalf("expected ErrHasWaitlist, got %v", err)
	}
	// After leaving the waitlist, the course is still full, so the student gets
	// ErrCourseFull (not ErrHasWaitlist) — proving the waitlist check is specific.
	if err := svc.LeaveWaitlist(w1, cID, "op"); err != nil {
		t.Fatalf("leave: %v", err)
	}
	if err := svc.CreateEnrollment(&model.Enrollment{StudentID: w1, CourseID: cID}, "op"); err != ErrCourseFull {
		t.Fatalf("expected ErrCourseFull after leaving waitlist, got %v", err)
	}
}

// ----------------------------- Concurrency on enrollment -----------------------------

// The store serialises writes (MaxOpenConns=1), so concurrent callers cannot
// race at the SQL level. These tests still exercise many goroutines to confirm
// the partial UNIQUE index + in-tx checks yield no duplicate enrollment and no
// oversell under contention.

func TestCreateEnrollment_ConcurrentNoDuplicate(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 5, "2026-09-01", "2026-09-30")
	st := makeStudent(t, svc, "甲")

	var wg sync.WaitGroup
	errs := make([]error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = svc.CreateEnrollment(&model.Enrollment{StudentID: st, CourseID: cID}, "op")
		}(i)
	}
	wg.Wait()

	ok := 0
	for _, e := range errs {
		if e == nil {
			ok++
		} else if e != ErrDuplicate {
			t.Fatalf("unexpected error: %v", e)
		}
	}
	if ok != 1 {
		t.Fatalf("expected exactly 1 successful enrollment, got %d", ok)
	}
	n, _ := svc.enrolledCount(cID)
	if n != 1 {
		t.Fatalf("expected 1 active enrollment, got %d", n)
	}
}

func TestCreateEnrollment_ConcurrentNoOversell(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")

	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := 0; i < 8; i++ {
		sid := makeStudent(t, svc, "学员")
		wg.Add(1)
		go func(i int, sid int64) {
			defer wg.Done()
			errs[i] = svc.CreateEnrollment(&model.Enrollment{StudentID: sid, CourseID: cID}, "op")
		}(i, sid)
	}
	wg.Wait()

	ok := 0
	for _, e := range errs {
		if e == nil {
			ok++
		} else if e != ErrCourseFull {
			t.Fatalf("unexpected error: %v", e)
		}
	}
	if ok != 1 {
		t.Fatalf("expected exactly 1 successful enrollment, got %d", ok)
	}
	n, _ := svc.enrolledCount(cID)
	if n != 1 {
		t.Fatalf("expected 1 active enrollment (no oversell), got %d", n)
	}
}

func TestUpdateCourse_ConcurrentExpandNoOversell(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	cID := makeCourse(t, svc, makeInstructor(t, svc, "张老师", true), 1, "2026-09-01", "2026-09-30")
	fillCourse(t, svc, cID, 1)
	for i := 0; i < 3; i++ {
		svc.JoinWaitlist(&model.WaitlistEntry{StudentID: makeStudent(t, svc, "候补"), CourseID: cID}, "op")
	}
	base, _ := svc.GetCourse(cID)

	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := *base
			c.Capacity = 3
			errs[i] = svc.UpdateCourse(&c, "admin")
		}(i)
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("goroutine %d: %v", i, e)
		}
	}
	// Net: capacity 3, 1 original + 2 promoted = 3 enrolled, 0 remaining, 1 waiting.
	n, _ := svc.enrolledCount(cID)
	if n != 3 {
		t.Fatalf("expected 3 enrolled, got %d", n)
	}
	rem, _ := svc.remainingSeats(cID)
	if rem != 0 {
		t.Fatalf("expected 0 remaining (no oversell), got %d", rem)
	}
	wp, _ := svc.ListWaitlist(cID, model.WaitlistStatusWaiting, 1, 10)
	if wp.Total != 1 {
		t.Fatalf("expected 1 waiting, got %d", wp.Total)
	}
	np, _ := svc.ListNotifications(0, cID, 1, 50)
	if np.Total != 2 {
		t.Fatalf("expected 2 promotion notifications, got %d", np.Total)
	}
}

// ----------------------------- Admin race vs enroll / waitlist -----------------------------
//
// JoinWaitlist and CreateEnrollment each write inside a transaction but read the
// course archive status (and, for JoinWaitlist, the capacity) OUTSIDE the
// transaction. When an admin concurrently archives or expands the course, that
// outside read can be stale: an enrollment can be created in an already-archived
// course, or a waitlist entry can be left in a course that now has free seats.
// These tests reproduce both races. The store serialises writes (MaxOpenConns=1),
// so the races surface as a goroutine's outside read landing before the admin tx
// and its write tx landing after it; each scenario runs many rounds to make the
// interleaving reliable.

// archiveAndCount atomically archives a course and snapshots its active
// enrollment count, within a single transaction. Holding the single writer
// connection during the archive means no enrollment tx can commit concurrently,
// so the snapshot is exactly the count at the archive instant. Any enrollment
// whose tx commits afterwards is a post-archive enrollment.
func archiveAndCount(t *testing.T, svc *Service, cID int64) int {
	t.Helper()
	var n int
	if err := svc.s.InTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE courses SET status=?, updated_at=? WHERE id=? AND deleted_at IS NULL`,
			model.CourseStatusArchived, now(), cID)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			return ErrNotFound
		}
		return tx.QueryRow(
			`SELECT COUNT(*) FROM enrollments WHERE course_id=? AND status='enrolled'`, cID).Scan(&n)
	}); err != nil {
		t.Fatalf("archive+count: %v", err)
	}
	return n
}

// archiveAndWaitingCount atomically archives a course and snapshots its waiting
// count, within a single transaction (see archiveAndCount for rationale).
func archiveAndWaitingCount(t *testing.T, svc *Service, cID int64) int {
	t.Helper()
	var n int
	if err := svc.s.InTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE courses SET status=?, updated_at=? WHERE id=? AND deleted_at IS NULL`,
			model.CourseStatusArchived, now(), cID)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			return ErrNotFound
		}
		return tx.QueryRow(
			`SELECT COUNT(*) FROM waitlist_entries WHERE course_id=? AND status='waiting'`, cID).Scan(&n)
	}); err != nil {
		t.Fatalf("archive+count: %v", err)
	}
	return n
}

// TestCreateEnrollment_ConcurrentArchiveRejectsPostArchiveEnroll reproduces the
// archive race on formal enrollment. Enrollment goroutines start (outside read
// sees "planned"), then the course is archived; any enrollment whose tx commits
// after the archive must be rejected. A correct implementation re-checks the
// archive status inside the tx, so the post-archive count never grows.
func TestCreateEnrollment_ConcurrentArchiveRejectsPostArchiveEnroll(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	inID := makeInstructor(t, svc, "张老师", true)
	const rounds, N = 30, 20
	for round := 0; round < rounds; round++ {
		cID := makeCourse(t, svc, inID, 50, "2026-09-01", "2026-09-30")
		students := make([]int64, N)
		for i := range students {
			students[i] = makeStudent(t, svc, "学员")
		}
		var wg sync.WaitGroup
		for i := 0; i < N; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_ = svc.CreateEnrollment(&model.Enrollment{StudentID: students[i], CourseID: cID}, "op")
			}(i)
		}
		runtime.Gosched() // let goroutines begin their outside reads
		e0 := archiveAndCount(t, svc, cID)
		wg.Wait()
		e1, _ := svc.enrolledCount(cID)
		if e1 != e0 {
			t.Fatalf("round %d: %d enrollments created after archive (e0=%d e1=%d)", round, e1-e0, e0, e1)
		}
	}
}

// TestJoinWaitlist_ConcurrentExpandLeavesNoWaitingWhenSeatsFree reproduces the
// capacity race on waitlist join. The course starts full (capacity 1) and is
// concurrently expanded well beyond the number of joiners, so free seats are
// guaranteed at the end. A correct implementation re-reads capacity inside the
// tx, so no waiting entry is created once seats are free. A stale outside
// capacity read lets a join slip in despite the freed seats.
func TestJoinWaitlist_ConcurrentExpandLeavesNoWaitingWhenSeatsFree(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	inID := makeInstructor(t, svc, "张老师", true)
	const rounds, N = 30, 15
	for round := 0; round < rounds; round++ {
		cID := makeCourse(t, svc, inID, 1, "2026-09-01", "2026-09-30")
		fillCourse(t, svc, cID, 1) // full
		students := make([]int64, N)
		for i := range students {
			students[i] = makeStudent(t, svc, "学员")
		}
		var wg sync.WaitGroup
		for i := 0; i < N; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_ = svc.JoinWaitlist(&model.WaitlistEntry{StudentID: students[i], CourseID: cID}, "op")
			}(i)
		}
		// Expand to a capacity far larger than the student count so free seats
		// are guaranteed; expansion auto-promotes any waiting entries it sees.
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := svc.GetCourse(cID)
			if err != nil {
				return
			}
			c.Capacity = 100
			_ = svc.UpdateCourse(c, "admin")
		}()
		wg.Wait()
		rem, _ := svc.remainingSeats(cID)
		wp, _ := svc.ListWaitlist(cID, model.WaitlistStatusWaiting, 1, 1000)
		if wp.Total > 0 && rem > 0 {
			t.Fatalf("round %d: %d waiting entries remain with %d free seats", round, wp.Total, rem)
		}
	}
}

// TestJoinWaitlist_ConcurrentArchiveRejectsPostArchiveJoin reproduces the
// archive race on waitlist join. Join goroutines start (outside read sees
// "planned") on a full course, then the course is archived; any join whose tx
// commits after the archive must be rejected. A correct implementation re-checks
// the archive status inside the tx, so the post-archive waiting count never grows.
func TestJoinWaitlist_ConcurrentArchiveRejectsPostArchiveJoin(t *testing.T) {
	defer setClock(t, "2026-09-05 10:00:00")()
	svc := newTestService(t)
	inID := makeInstructor(t, svc, "张老师", true)
	const rounds, N = 30, 20
	for round := 0; round < rounds; round++ {
		cID := makeCourse(t, svc, inID, 1, "2026-09-01", "2026-09-30")
		fillCourse(t, svc, cID, 1) // full so joins can legitimately happen pre-archive
		students := make([]int64, N)
		for i := range students {
			students[i] = makeStudent(t, svc, "学员")
		}
		var wg sync.WaitGroup
		for i := 0; i < N; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_ = svc.JoinWaitlist(&model.WaitlistEntry{StudentID: students[i], CourseID: cID}, "op")
			}(i)
		}
		runtime.Gosched() // let goroutines begin their outside reads
		w0 := archiveAndWaitingCount(t, svc, cID)
		wg.Wait()
		wp, _ := svc.ListWaitlist(cID, model.WaitlistStatusWaiting, 1, 1000)
		if w1 := int(wp.Total); w1 != w0 {
			t.Fatalf("round %d: %d waiting entries created after archive (w0=%d w1=%d)", round, w1-w0, w0, w1)
		}
	}
}
