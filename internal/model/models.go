package model

import "time"

// Status constants shared across the domain.

const (
	StudentStatusActive   = "active"
	StudentStatusInactive = "inactive"

	CourseStatusPlanned  = "planned"
	CourseStatusActive   = "active"
	CourseStatusArchived = "archived"

	SessionStatusScheduled = "scheduled"
	SessionStatusCompleted = "completed"
	SessionStatusCancelled = "cancelled"

	EnrollmentStatusEnrolled  = "enrolled"
	EnrollmentStatusCancelled = "cancelled"

	// WaitlistEntry status: waiting=排队中, promoted=已转正, cancelled=已退出.
	WaitlistStatusWaiting   = "waiting"
	WaitlistStatusPromoted  = "promoted"
	WaitlistStatusCancelled = "cancelled"

	AttendanceStatusNormal = "normal"
	AttendanceStatusLate   = "late"
	AttendanceStatusLeave  = "leave"
	AttendanceStatusAbsent = "absent"

	// Notification channels/types.
	NotifyTypePromotion = "promotion"
)

// Student 学员. Soft-deleted via DeletedAt.
type Student struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	Phone     string     `json:"phone"`
	Email     string     `json:"email"`
	Status    string     `json:"status"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

// Instructor 讲师. enabled gate used when creating a course.
type Instructor struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Phone     string    `json:"phone"`
	Email     string    `json:"email"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CourseCategory 课程类别 (seeded sample data).
type CourseCategory struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Course 课程. Soft-deleted via DeletedAt.
type Course struct {
	ID           int64      `json:"id"`
	Title        string     `json:"title"`
	CategoryID   *int64     `json:"category_id,omitempty"`
	Description  string     `json:"description"`
	InstructorID int64      `json:"instructor_id"`
	Capacity     int        `json:"capacity"`
	StartDate    string     `json:"start_date"` // YYYY-MM-DD
	EndDate      string     `json:"end_date"`   // YYYY-MM-DD
	Status       string     `json:"status"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	DeletedAt    *time.Time `json:"deleted_at,omitempty"`
}

// Session 课次.
type Session struct {
	ID           int64     `json:"id"`
	CourseID     int64     `json:"course_id"`
	InstructorID int64     `json:"instructor_id"`
	Title        string    `json:"title"`
	StartTime    time.Time `json:"start_time"`
	EndTime      time.Time `json:"end_time"`
	Location     string    `json:"location"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Enrollment 报名单.
type Enrollment struct {
	ID          int64      `json:"id"`
	StudentID   int64      `json:"student_id"`
	CourseID    int64      `json:"course_id"`
	Status      string     `json:"status"`
	Operator    string     `json:"operator"`
	EnrolledAt  time.Time  `json:"enrolled_at"`
	CancelledAt *time.Time `json:"cancelled_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// Attendance 考勤记录.
type Attendance struct {
	ID          int64      `json:"id"`
	SessionID   int64      `json:"session_id"`
	StudentID   int64      `json:"student_id"`
	Status      string     `json:"status"`
	CheckInTime *time.Time `json:"check_in_time,omitempty"`
	Reason      string     `json:"reason,omitempty"`
	Operator    string     `json:"operator"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// AuditLog 审计日志. Records operator+time for status changes and corrections.
type AuditLog struct {
	ID         int64     `json:"id"`
	Action     string    `json:"action"`
	EntityType string    `json:"entity_type"`
	EntityID   int64     `json:"entity_id"`
	Operator   string    `json:"operator"`
	Detail     string    `json:"detail"`
	CreatedAt  time.Time `json:"created_at"`
}

// WaitlistEntry 课程候补记录. An active student waiting for a full course.
// position is the queue ordering number (smaller = earlier); only meaningful
// among rows whose status='waiting'. contact_* hold the student's reachable info
// captured at application time.
type WaitlistEntry struct {
	ID        int64     `json:"id"`
	StudentID int64     `json:"student_id"`
	CourseID  int64     `json:"course_id"`
	Position  int       `json:"position"`
	Status    string    `json:"status"`
	Contact   string    `json:"contact"`
	AppliedAt time.Time `json:"applied_at"`
	Operator  string    `json:"operator"`
	// PromotedTo points to the enrollment created on promotion, if any.
	PromotedTo *int64    `json:"promoted_to,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Notification 通知记录. A durable record of a message sent to a student,
// e.g. when a waitlist entry is promoted to a formal enrollment.
type Notification struct {
	ID        int64     `json:"id"`
	Type      string    `json:"type"`
	StudentID int64     `json:"student_id"`
	CourseID  int64     `json:"course_id"`
	Channel   string    `json:"channel"` // e.g. "sms", "email"
	Content   string    `json:"content"`
	Operator  string    `json:"operator"`
	CreatedAt time.Time `json:"created_at"`
}

// Page holds a paginated slice plus total count.
type Page[T any] struct {
	Items []T   `json:"items"`
	Total int64 `json:"total"`
	Page  int   `json:"page"`
	Size  int   `json:"size"`
}
