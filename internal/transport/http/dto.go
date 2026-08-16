package http

import (
	"net/http"
	"strings"
	"time"

	"github.com/benzhi/training-attendance/internal/model"
)

// Merged create/update request payloads. Update handlers inject the path id.

type studentReq struct {
	Name   string `json:"name"`
	Phone  string `json:"phone"`
	Email  string `json:"email"`
	Status string `json:"status"`
}

func (r *studentReq) toModel(id int64) *model.Student {
	return &model.Student{ID: id, Name: r.Name, Phone: r.Phone, Email: r.Email, Status: r.Status}
}

type instructorReq struct {
	Name    string `json:"name"`
	Phone   string `json:"phone"`
	Email   string `json:"email"`
	Enabled *bool  `json:"enabled"`
}

func (r *instructorReq) toModel(id int64) *model.Instructor {
	in := &model.Instructor{ID: id, Name: r.Name, Phone: r.Phone, Email: r.Email, Enabled: true}
	if r.Enabled != nil {
		in.Enabled = *r.Enabled
	}
	return in
}

type courseReq struct {
	Title        string `json:"title"`
	CategoryID   *int64 `json:"category_id"`
	Description  string `json:"description"`
	InstructorID int64  `json:"instructor_id"`
	Capacity     int    `json:"capacity"`
	StartDate    string `json:"start_date"`
	EndDate      string `json:"end_date"`
	Status       string `json:"status"`
}

func (r *courseReq) toModel(id int64) *model.Course {
	return &model.Course{ID: id, Title: r.Title, CategoryID: r.CategoryID, Description: r.Description,
		InstructorID: r.InstructorID, Capacity: r.Capacity, StartDate: r.StartDate, EndDate: r.EndDate, Status: r.Status}
}

type sessionReq struct {
	Title     string    `json:"title"`
	StartTime time.Time `json:"start_time"`
	EndTime   time.Time `json:"end_time"`
	Location  string    `json:"location"`
	Status    string    `json:"status"`
}

func (r *sessionReq) toModel(id, courseID int64) *model.Session {
	return &model.Session{ID: id, CourseID: courseID, Title: r.Title, StartTime: r.StartTime,
		EndTime: r.EndTime, Location: r.Location, Status: r.Status}
}

type enrollmentReq struct {
	StudentID int64 `json:"student_id"`
	CourseID  int64 `json:"course_id"`
}

func (r *enrollmentReq) toModel() *model.Enrollment {
	return &model.Enrollment{StudentID: r.StudentID, CourseID: r.CourseID}
}

type attendanceReq struct {
	StudentID   int64      `json:"student_id"`
	Status      string     `json:"status"`
	CheckInTime *time.Time `json:"check_in_time"`
}

func (r *attendanceReq) toModel(sessionID int64) *model.Attendance {
	return &model.Attendance{SessionID: sessionID, StudentID: r.StudentID, Status: r.Status, CheckInTime: r.CheckInTime}
}

type correctAttendanceReq struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
}

// leaveReq is the create-leave-application payload.
type leaveReq struct {
	StudentID  int64  `json:"student_id"`
	SessionID  int64  `json:"session_id"`
	Type       string `json:"type"`
	Reason     string `json:"reason"`
	Attachment string `json:"attachment"`
}

func (r *leaveReq) toModel() *model.LeaveApplication {
	return &model.LeaveApplication{
		StudentID: r.StudentID, SessionID: r.SessionID, Type: r.Type,
		Reason: r.Reason, Attachment: r.Attachment,
	}
}

// reviewLeaveReq carries the review decision and supplementary remark.
type reviewLeaveReq struct {
	Decision string `json:"decision"` // approved/rejected/revoked
	Remark   string `json:"remark"`   // 补充说明 (结课课次审批必填)
}

// paging extracts page/size from a request.
func paging(r *http.Request) (int, int) {
	return atoi(r.URL.Query().Get("page")), atoi(r.URL.Query().Get("size"))
}

// atoi parses a non-negative int from a query string.
func atoi(s string) int {
	n := 0
	for _, c := range strings.TrimSpace(s) {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// atoi64 parses an int64 path/query value.
func atoi64(s string) int64 {
	var n int64
	for _, c := range strings.TrimSpace(s) {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int64(c-'0')
	}
	return n
}
