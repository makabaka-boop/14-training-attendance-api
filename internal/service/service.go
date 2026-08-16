// Package service implements the business rules of the attendance service.
package service

import (
	"database/sql"
	"errors"
	"math"
	"strconv"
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
	ErrDuplicate        = errors.New("重复操作")
	ErrCourseFull       = errors.New("课程已满")
	ErrOverlap          = errors.New("时间段重叠")
	ErrCancelTooLate    = errors.New("首个课次已开始，无法取消报名")
	ErrCheckInTooEarly  = errors.New("签到时间不得早于课次开始前一小时")
	ErrCorrectionNeed   = errors.New("已结课课次考勤须通过更正接口修改并填写原因")
	ErrNotEnded         = errors.New("课程尚未结束")
	ErrBadDateRange     = errors.New("日期范围参数必须完整合法")
	ErrInvalidThreshold = errors.New("出勤率阈值需在0至1之间")
)

// Attendance-threshold configuration. The threshold is the minimum fraction of
// normal/late attendance (out of all non-cancelled sessions) required to earn
// a certificate.
const (
	DefaultAttendanceThreshold = 0.8
	MinAttendanceThreshold     = 0.0
	MaxAttendanceThreshold     = 1.0
)

// Config carries tunable service settings.
type Config struct {
	AttendanceThreshold float64
}

// DefaultConfig returns the default configuration.
func DefaultConfig() Config {
	return Config{AttendanceThreshold: DefaultAttendanceThreshold}
}

// ValidateThreshold clamps/validates a threshold value. It returns the default
// when the value is out of the legal range [0, 1].
func ValidateThreshold(t float64) (float64, error) {
	if math.IsNaN(t) || t < MinAttendanceThreshold || t > MaxAttendanceThreshold {
		return DefaultAttendanceThreshold, ErrInvalidThreshold
	}
	return t, nil
}

// ParseThreshold parses an env-style threshold string (a fraction in [0,1]).
// An empty string yields the default; an invalid value yields the default + error.
func ParseThreshold(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return DefaultAttendanceThreshold, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return DefaultAttendanceThreshold, ErrInvalidThreshold
	}
	return ValidateThreshold(f)
}

// Service holds business logic and orchestrates the store.
type Service struct {
	s         *store.Store
	threshold float64
}

// New constructs a Service with the default attendance threshold.
func New(s *store.Store) *Service {
	return &Service{s: s, threshold: DefaultAttendanceThreshold}
}

// NewWithConfig constructs a Service with the given configuration. An invalid
// threshold falls back to the default.
func NewWithConfig(s *store.Store, cfg Config) *Service {
	t, err := ValidateThreshold(cfg.AttendanceThreshold)
	if err != nil {
		t = DefaultAttendanceThreshold
	}
	return &Service{s: s, threshold: t}
}

// Threshold returns the configured attendance threshold.
func (svc *Service) Threshold() float64 { return svc.threshold }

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
