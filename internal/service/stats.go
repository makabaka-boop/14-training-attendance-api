package service

import (
	"errors"
	"time"
)

// TodaySessionsResult summarises today's sessions for the service.
type TodaySessionsResult struct {
	Total       int `json:"total"`
	Completed   int `json:"completed"`
	Scheduled   int `json:"scheduled"`
	InProgress  int `json:"in_progress"`
}

// TodaySessions returns counts of sessions whose start_time is today.
func (svc *Service) TodaySessions() (*TodaySessionsResult, error) {
	today := now().Format("2006-01-02")
	r := &TodaySessionsResult{}
	if err := svc.s.DB.QueryRow(
		`SELECT COUNT(*) FROM sessions WHERE substr(start_time,1,10)=?`, today).Scan(&r.Total); err != nil {
		return nil, err
	}
	if err := svc.s.DB.QueryRow(
		`SELECT COUNT(*) FROM sessions WHERE substr(start_time,1,10)=? AND status='completed'`, today).Scan(&r.Completed); err != nil {
		return nil, err
	}
	if err := svc.s.DB.QueryRow(
		`SELECT COUNT(*) FROM sessions WHERE substr(start_time,1,10)=? AND status='scheduled'`, today).Scan(&r.Scheduled); err != nil {
		return nil, err
	}
	// In progress: started today but not yet ended.
	if err := svc.s.DB.QueryRow(
		`SELECT COUNT(*) FROM sessions WHERE substr(start_time,1,10)=? AND start_time<=? AND end_time>?`, today, now(), now()).Scan(&r.InProgress); err != nil {
		return nil, err
	}
	return r, nil
}

// PendingCheckinResult reports enrolled students still needing attendance.
type PendingCheckinResult struct {
	TotalEnrolled    int `json:"total_enrolled"`
	CheckedIn        int `json:"checked_in"`
	Pending          int `json:"pending"`
}

// PendingCheckin counts students enrolled in today's sessions who have no attendance yet.
func (svc *Service) PendingCheckin() (*PendingCheckinResult, error) {
	today := now().Format("2006-01-02")
	r := &PendingCheckinResult{}
	// Total enrollments for courses that have a session today.
	if err := svc.s.DB.QueryRow(
		`SELECT COUNT(DISTINCT e.student_id || '-' || s.id) FROM enrollments e
		 JOIN sessions s ON s.course_id = e.course_id
		 WHERE date(s.start_time)=? AND s.status!='cancelled' AND e.status='enrolled'`, today).Scan(&r.TotalEnrolled); err != nil {
		return nil, err
	}
	if err := svc.s.DB.QueryRow(
		`SELECT COUNT(*) FROM attendance a JOIN sessions s ON s.id=a.session_id WHERE date(s.start_time)=?`, today).Scan(&r.CheckedIn); err != nil {
		return nil, err
	}
	r.Pending = r.TotalEnrolled - r.CheckedIn
	return r, nil
}

// AttendanceRateResult is the per-course attendance breakdown.
type AttendanceRateResult struct {
	CourseID        int64   `json:"course_id"`
	TotalExpected   int     `json:"total_expected"`
	Attended        int     `json:"attended"`
	Normal          int     `json:"normal"`
	Late            int     `json:"late"`
	Leave           int     `json:"leave"`
	Absent          int     `json:"absent"`
	AttendanceRate  float64 `json:"attendance_rate"`
}

// CourseAttendanceRate computes the attendance rate for a course across its sessions.
func (svc *Service) CourseAttendanceRate(courseID int64) (*AttendanceRateResult, error) {
	if _, err := svc.GetCourse(courseID); err != nil {
		return nil, err
	}
	r := &AttendanceRateResult{CourseID: courseID}
	// Expected = enrolled students * non-cancelled sessions.
	if err := svc.s.DB.QueryRow(
		`SELECT (SELECT COUNT(*) FROM enrollments WHERE course_id=? AND status='enrolled')
		 * (SELECT COUNT(*) FROM sessions WHERE course_id=? AND status!='cancelled')`,
		courseID, courseID).Scan(&r.TotalExpected); err != nil {
		return nil, err
	}
	rows, err := svc.s.DB.Query(
		`SELECT a.status FROM attendance a JOIN sessions s ON s.id=a.session_id WHERE s.course_id=?`, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		if err := rows.Scan(&st); err != nil {
			return nil, err
		}
		switch st {
		case "normal":
			r.Normal++
		case "late":
			r.Late++
		case "leave":
			r.Leave++
		case "absent":
			r.Absent++
		}
	}
	r.Attended = r.Normal + r.Late // present; leave counted separately
	if r.TotalExpected > 0 {
		r.AttendanceRate = float64(r.Attended) / float64(r.TotalExpected)
	}
	return r, nil
}

// InstructorHoursResult summarises teaching hours in a date range.
type InstructorHoursResult struct {
	InstructorID int64   `json:"instructor_id"`
	SessionCount int     `json:"session_count"`
	TotalHours   float64 `json:"total_hours"`
}

// InstructorHours tallies completed/scheduled session durations in [start,end].
func (svc *Service) InstructorHours(instructorID int64, start, end string) (*InstructorHoursResult, error) {
	if err := validateDateRange(start, end); err != nil {
		return nil, err
	}
	if start == "" && end == "" {
		return nil, ErrBadDateRange
	}
	r := &InstructorHoursResult{InstructorID: instructorID}
	rows, err := svc.s.DB.Query(
		`SELECT start_time, end_time FROM sessions WHERE instructor_id=? AND status!='cancelled'
		 AND substr(start_time,1,10)>=? AND substr(start_time,1,10)<=?`, instructorID, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	total := 0.0
	for rows.Next() {
		var s, e time.Time
		if err := rows.Scan(&s, &e); err != nil {
			return nil, err
		}
		total += e.Sub(s).Hours()
		r.SessionCount++
	}
	r.TotalHours = float64(int64(total*100+0.5)) / 100 // two decimals
	return r, nil
}

// fieldErr is a helper to build a field-level validation error.
func fieldErr(fields map[string]string) error {
	return &FieldError{Fields: fields}
}

// FieldError carries field-level validation messages.
type FieldError struct {
	Fields map[string]string
}

func (e *FieldError) Error() string {
	if e == nil || len(e.Fields) == 0 {
		return "validation failed"
	}
	for k, v := range e.Fields {
		return k + ": " + v
	}
	return "validation failed"
}

// IsFieldError reports whether err is a *FieldError.
func IsFieldError(err error) (*FieldError, bool) {
	var fe *FieldError
	if errors.As(err, &fe) {
		return fe, true
	}
	return nil, false
}
