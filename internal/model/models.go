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

	AttendanceStatusNormal = "normal"
	AttendanceStatusLate   = "late"
	AttendanceStatusLeave  = "leave"
	AttendanceStatusAbsent = "absent"

	// Leave application types.
	LeaveTypeSick     = "sick"     // 病假
	LeaveTypePersonal = "personal" // 事假
	LeaveTypeOther    = "other"    // 其他

	// Leave application statuses.
	LeaveStatusPending  = "pending"  // 待审批
	LeaveStatusApproved = "approved" // 通过
	LeaveStatusRejected = "rejected" // 驳回
	LeaveStatusRevoked  = "revoked"  // 撤销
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
// Corrected records that the row was modified via the correction interface;
// such records are never overwritten by an automatic leave approval.
type Attendance struct {
	ID          int64      `json:"id"`
	SessionID   int64      `json:"session_id"`
	StudentID   int64      `json:"student_id"`
	Status      string     `json:"status"`
	CheckInTime *time.Time `json:"check_in_time,omitempty"`
	Reason      string     `json:"reason,omitempty"`
	Operator    string     `json:"operator"`
	Corrected   bool       `json:"corrected"`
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

// LeaveApplication 请假申请. A student files it against a specific session of a
// course they are enrolled in; an admin (教务) then approves, rejects or revokes it.
type LeaveApplication struct {
	ID         int64      `json:"id"`
	StudentID  int64      `json:"student_id"`
	SessionID  int64      `json:"session_id"`
	CourseID   int64      `json:"course_id"`
	Type       string     `json:"type"`                 // 请假类型: sick/personal/other
	Reason     string     `json:"reason"`               // 原因
	Attachment string     `json:"attachment,omitempty"` // 附件地址
	Status     string     `json:"status"`               // pending/approved/rejected/revoked
	Remark     string     `json:"remark,omitempty"`     // 审批补充说明 (结课课次审批必填)
	Operator   string     `json:"operator"`             // 审批操作者
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	ReviewedAt *time.Time `json:"reviewed_at,omitempty"`
}

// Page holds a paginated slice plus total count.
type Page[T any] struct {
	Items []T   `json:"items"`
	Total int64 `json:"total"`
	Page  int   `json:"page"`
	Size  int   `json:"size"`
}
