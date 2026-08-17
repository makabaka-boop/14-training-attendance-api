// Package service implements the business rules of the attendance service.
package service

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/benzhi/training-attendance/internal/model"
	"github.com/benzhi/training-attendance/internal/store"
)

// Common sentinel errors mapped to response.Error in transport.
var (
	ErrNotFound         = errors.New("资源不存在")
	ErrStudentInvalid   = errors.New("学员无效")
	ErrInstructorOff    = errors.New("讲师未启用")
	ErrCourseArchived   = errors.New("课程已归档")
	ErrDuplicate        = errors.New("重复操作")
	ErrCourseFull       = errors.New("课程已满")
	ErrOverlap          = errors.New("时间段重叠")
	ErrCancelTooLate    = errors.New("首个课次已开始，无法取消报名")
	ErrCheckInTooEarly  = errors.New("签到时间不得早于课次开始前一小时")
	ErrCorrectionNeed   = errors.New("已结课课次考勤须通过更正接口修改并填写原因")
	ErrNotEnded         = errors.New("课程尚未结束")
	ErrBadDateRange     = errors.New("日期范围参数必须完整合法")
	ErrWaitlistFull     = errors.New("课程未满，无需加入候补")
	ErrHasEnrollment    = errors.New("已有正式报名，无需候补")
	ErrNotWaiting       = errors.New("无有效候补记录")
	ErrReorderInvalid   = errors.New("排序参数无效")
	ErrCapacityTooSmall = errors.New("容量不得小于当前有效报名数")
	ErrHasWaitlist      = errors.New("学员已在候补队列中，无法直接报名")
)

// Service holds business logic and orchestrates the store.
type Service struct {
	s *store.Store
}

// New constructs a Service.
func New(s *store.Store) *Service {
	return &Service{s: s}
}

// Clock is a package variable so tests can override the wall clock.
var Clock = func() time.Time { return time.Now().UTC() }

// now returns the current logical time (overridable in tests via Clock).
func now() time.Time { return Clock() }

// CreateStudent validates and inserts a student.
func (svc *Service) CreateStudent(st *model.Student) error {
	if err := validateStudent(st); err != nil {
		return err
	}
	if st.Status == "" {
		st.Status = model.StudentStatusActive
	}
	t := now()
	st.CreatedAt, st.UpdatedAt = t, t
	res, err := svc.s.DB.Exec(
		`INSERT INTO students(name,phone,email,status,created_at,updated_at) VALUES(?,?,?,?,?,?)`,
		st.Name, st.Phone, st.Email, st.Status, t, t)
	if err != nil {
		return err
	}
	st.ID, _ = res.LastInsertId()
	return nil
}

// scanStudent scans a student row.
func scanStudent(s scanner) (*model.Student, error) {
	st := &model.Student{}
	err := s.Scan(&st.ID, &st.Name, &st.Phone, &st.Email, &st.Status, &st.CreatedAt, &st.UpdatedAt, &st.DeletedAt)
	return st, err
}

// GetStudent returns a non-deleted student by id.
func (svc *Service) GetStudent(id int64) (*model.Student, error) {
	st, err := scanStudent(svc.s.DB.QueryRow(
		`SELECT id,name,phone,email,status,created_at,updated_at,deleted_at FROM students WHERE id=? AND deleted_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return st, err
}

// UpdateStudent modifies a non-deleted student.
func (svc *Service) UpdateStudent(st *model.Student) error {
	if err := validateStudent(st); err != nil {
		return err
	}
	res, err := svc.s.DB.Exec(
		`UPDATE students SET name=?,phone=?,email=?,status=?,updated_at=? WHERE id=? AND deleted_at IS NULL`,
		st.Name, st.Phone, st.Email, st.Status, now(), st.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteStudent soft-deletes a student; historical enrollments/attendance remain.
func (svc *Service) DeleteStudent(id int64) error {
	t := now()
	res, err := svc.s.DB.Exec(`UPDATE students SET status=?,deleted_at=?,updated_at=? WHERE id=? AND deleted_at IS NULL`,
		model.StudentStatusInactive, t, t, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListStudents returns paginated, optionally keyword-filtered students.
func (svc *Service) ListStudents(page, size int, keyword string) (*model.Page[*model.Student], error) {
	page, size = clampPage(page, size)
	where, args := "deleted_at IS NULL", []any{}
	if kw := strings.TrimSpace(keyword); kw != "" {
		where += " AND (name LIKE ? OR phone LIKE ? OR email LIKE ?)"
		kw = "%" + kw + "%"
		args = append(args, kw, kw, kw)
	}
	return listPage(svc.s.DB, "students",
		"id,name,phone,email,status,created_at,updated_at,deleted_at", where, "ORDER BY id DESC", args, page, size, scanStudent)
}

// CreateInstructor inserts a new instructor.
func (svc *Service) CreateInstructor(in *model.Instructor) error {
	if strings.TrimSpace(in.Name) == "" {
		return errors.New("讲师姓名必填")
	}
	t := now()
	in.CreatedAt, in.UpdatedAt = t, t
	res, err := svc.s.DB.Exec(
		`INSERT INTO instructors(name,phone,email,enabled,created_at,updated_at) VALUES(?,?,?,?,?,?)`,
		in.Name, in.Phone, in.Email, in.Enabled, t, t)
	if err != nil {
		return err
	}
	in.ID, _ = res.LastInsertId()
	return nil
}

// scanInstructor scans an instructor row (enabled stored as INTEGER 0/1).
func scanInstructor(s scanner) (*model.Instructor, error) {
	in := &model.Instructor{}
	var enabled int
	err := s.Scan(&in.ID, &in.Name, &in.Phone, &in.Email, &enabled, &in.CreatedAt, &in.UpdatedAt)
	in.Enabled = enabled == 1
	return in, err
}

// GetInstructor returns an instructor by id.
func (svc *Service) GetInstructor(id int64) (*model.Instructor, error) {
	in, err := scanInstructor(svc.s.DB.QueryRow(
		`SELECT id,name,phone,email,enabled,created_at,updated_at FROM instructors WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return in, err
}

// UpdateInstructor modifies an instructor.
func (svc *Service) UpdateInstructor(in *model.Instructor) error {
	if strings.TrimSpace(in.Name) == "" {
		return errors.New("讲师姓名必填")
	}
	res, err := svc.s.DB.Exec(
		`UPDATE instructors SET name=?,phone=?,email=?,enabled=?,updated_at=? WHERE id=?`,
		in.Name, in.Phone, in.Email, in.Enabled, now(), in.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteInstructor removes an instructor (no soft-delete requirement).
func (svc *Service) DeleteInstructor(id int64) error {
	res, err := svc.s.DB.Exec(`DELETE FROM instructors WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListInstructors returns paginated instructors.
func (svc *Service) ListInstructors(page, size int, keyword string) (*model.Page[*model.Instructor], error) {
	page, size = clampPage(page, size)
	where, args := "1=1", []any{}
	if kw := strings.TrimSpace(keyword); kw != "" {
		where += " AND (name LIKE ? OR phone LIKE ? OR email LIKE ?)"
		kw = "%" + kw + "%"
		args = append(args, kw, kw, kw)
	}
	return listPage(svc.s.DB, "instructors",
		"id,name,phone,email,enabled,created_at,updated_at", where, "ORDER BY id DESC", args, page, size, scanInstructor)
}

// ListCategories returns all course categories (sample seed data).
func (svc *Service) ListCategories() ([]*model.CourseCategory, error) {
	rows, err := svc.s.DB.Query(`SELECT id,name,created_at FROM course_categories ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*model.CourseCategory{}
	for rows.Next() {
		c := &model.CourseCategory{}
		if err := rows.Scan(&c.ID, &c.Name, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// validateStudent checks required fields and produces field-level errors.
func validateStudent(st *model.Student) error {
	if strings.TrimSpace(st.Name) == "" {
		return errors.New("学员姓名必填")
	}
	if st.Status != "" && st.Status != model.StudentStatusActive && st.Status != model.StudentStatusInactive {
		return errors.New("学员状态无效")
	}
	return nil
}

// clampPage normalises pagination params to safe bounds.
func clampPage(page, size int) (int, int) {
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 20
	}
	return page, size
}
