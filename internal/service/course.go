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
	attCols     = "id,session_id,student_id,status,check_in_time,reason,operator,corrected,created_at,updated_at"
	auditCols   = "id,action,entity_type,entity_id,operator,detail,created_at"
	leaveCols   = "id,student_id,session_id,course_id,type,reason,attachment,status,remark,operator,created_at,updated_at,reviewed_at"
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
	var corrected int
	err := s.Scan(&a.ID, &a.SessionID, &a.StudentID, &a.Status, &a.CheckInTime, &a.Reason, &a.Operator, &corrected, &a.CreatedAt, &a.UpdatedAt)
	a.Corrected = corrected == 1
	return a, err
}

func scanLeave(s scanner) (*model.LeaveApplication, error) {
	l := &model.LeaveApplication{}
	err := s.Scan(&l.ID, &l.StudentID, &l.SessionID, &l.CourseID, &l.Type, &l.Reason, &l.Attachment,
		&l.Status, &l.Remark, &l.Operator, &l.CreatedAt, &l.UpdatedAt, &l.ReviewedAt)
	return l, err
}

// validLeaveType reports whether s is an accepted leave type.
func validLeaveType(s string) bool {
	switch s {
	case model.LeaveTypeSick, model.LeaveTypePersonal, model.LeaveTypeOther:
		return true
	}
	return false
}

// isUniqueViolation reports whether err is a SQLite UNIQUE constraint failure.
// modernc.org/sqlite surfaces it as "constraint failed: UNIQUE constraint failed: ...".
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed")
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

// UpdateCourse modifies a course, re-checking the validation rules.
func (svc *Service) UpdateCourse(c *model.Course) error {
	if errs := validateCourse(c); len(errs) > 0 {
		return fieldErr(errs)
	}
	if _, err := svc.GetCourse(c.ID); err != nil {
		return err
	}
	if c.Status == "" {
		c.Status = model.CourseStatusPlanned
	}
	res, err := svc.s.DB.Exec(
		`UPDATE courses SET title=?,category_id=?,description=?,instructor_id=?,capacity=?,start_date=?,end_date=?,status=?,updated_at=?
		 WHERE id=? AND deleted_at IS NULL`,
		strings.TrimSpace(c.Title), c.CategoryID, c.Description, c.InstructorID, c.Capacity,
		c.StartDate, c.EndDate, c.Status, now(), c.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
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

// CreateEnrollment requires a valid student and a non-full course, no duplicates.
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
		return errors.New("课程已归档")
	}
	var dup int
	if err := svc.s.DB.QueryRow(
		`SELECT COUNT(*) FROM enrollments WHERE student_id=? AND course_id=? AND status='enrolled'`,
		e.StudentID, e.CourseID).Scan(&dup); err != nil {
		return err
	}
	if dup > 0 {
		return ErrDuplicate
	}
	count, err := svc.enrolledCount(e.CourseID)
	if err != nil {
		return err
	}
	if count >= c.Capacity {
		return ErrCourseFull
	}
	t := now()
	e.Status, e.Operator, e.EnrolledAt, e.CreatedAt, e.UpdatedAt = model.EnrollmentStatusEnrolled, operator, t, t, t
	res, err := svc.s.DB.Exec(
		`INSERT INTO enrollments(student_id,course_id,status,operator,enrolled_at,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?)`,
		e.StudentID, e.CourseID, e.Status, operator, t, t, t)
	if err != nil {
		return err
	}
	e.ID, _ = res.LastInsertId()
	return nil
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
func (svc *Service) CancelEnrollment(id int64, operator string) error {
	e, err := svc.GetEnrollment(id)
	if err != nil {
		return err
	}
	if e.Status != model.EnrollmentStatusEnrolled {
		return ErrDuplicate
	}
	var firstStart sql.NullString
	if err := svc.s.DB.QueryRow(
		`SELECT MIN(start_time) FROM sessions WHERE course_id=? AND status!='cancelled'`, e.CourseID).Scan(&firstStart); err != nil {
		return err
	}
	if firstStart.Valid {
		// modernc returns aggregated DATETIME as "2006-01-02 15:04:05 -0700 MST".
		for _, layout := range []string{"2006-01-02 15:04:05 -0700 MST", time.RFC3339, "2006-01-02 15:04:05"} {
			if t, perr := time.Parse(layout, firstStart.String); perr == nil {
				if !now().Before(t) {
					return ErrCancelTooLate
				}
				break
			}
		}
	}
	t := now()
	_, err = svc.s.DB.Exec(
		`UPDATE enrollments SET status=?,cancelled_at=?,operator=?,updated_at=? WHERE id=?`,
		model.EnrollmentStatusCancelled, t, operator, t, id)
	return err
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
		`UPDATE attendance SET status=?,reason=?,operator=?,corrected=1,updated_at=? WHERE session_id=? AND student_id=?`,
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
