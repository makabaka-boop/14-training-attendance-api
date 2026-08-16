package http

import (
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/benzhi/training-attendance/internal/service"
)

// Router builds the configured *http.ServeMux with all routes and middleware.
func Router(svc *service.Service) http.Handler {
	h := NewHandler(svc)
	mux := http.NewServeMux()

	// Health check (unauthenticated, no body logging noise).
	mux.HandleFunc("GET /health", h.health)

	// Students (soft-deleted via DELETE).
	mux.HandleFunc("POST /api/students", h.createStudent)
	mux.HandleFunc("GET /api/students", h.listStudents)
	mux.HandleFunc("GET /api/students/{id}", h.getStudent)
	mux.HandleFunc("PUT /api/students/{id}", h.updateStudent)
	mux.HandleFunc("DELETE /api/students/{id}", h.deleteStudent)

	// Instructors.
	mux.HandleFunc("POST /api/instructors", h.createInstructor)
	mux.HandleFunc("GET /api/instructors", h.listInstructors)
	mux.HandleFunc("GET /api/instructors/{id}", h.getInstructor)
	mux.HandleFunc("PUT /api/instructors/{id}", h.updateInstructor)
	mux.HandleFunc("DELETE /api/instructors/{id}", h.deleteInstructor)

	// Course categories (sample seed data).
	mux.HandleFunc("GET /api/categories", h.listCategories)

	// Courses (soft-deleted via DELETE, archive action).
	mux.HandleFunc("POST /api/courses", h.createCourse)
	mux.HandleFunc("GET /api/courses", h.listCourses)
	mux.HandleFunc("GET /api/courses/{id}", h.getCourse)
	mux.HandleFunc("PUT /api/courses/{id}", h.updateCourse)
	mux.HandleFunc("POST /api/courses/{id}/archive", h.archiveCourse)
	mux.HandleFunc("DELETE /api/courses/{id}", h.deleteCourse)

	// Sessions.
	mux.HandleFunc("POST /api/courses/{id}/sessions", h.createSession)
	mux.HandleFunc("GET /api/sessions", h.listSessions)
	mux.HandleFunc("GET /api/sessions/{id}", h.getSession)
	mux.HandleFunc("PUT /api/sessions/{id}", h.updateSession)
	mux.HandleFunc("POST /api/sessions/{id}/complete", h.completeSession)

	// Enrollments.
	mux.HandleFunc("POST /api/enrollments", h.createEnrollment)
	mux.HandleFunc("GET /api/enrollments", h.listEnrollments)
	mux.HandleFunc("GET /api/enrollments/{id}", h.getEnrollment)
	mux.HandleFunc("POST /api/enrollments/{id}/cancel", h.cancelEnrollment)

	// Attendance.
	mux.HandleFunc("POST /api/sessions/{id}/attendance", h.recordAttendance)
	mux.HandleFunc("PUT /api/sessions/{id}/attendance/{student_id}/correct", h.correctAttendance)
	mux.HandleFunc("POST /api/courses/{id}/batch-absent", h.batchAbsent)
	mux.HandleFunc("GET /api/sessions/{id}/attendance", h.listAttendance)

	// Stats.
	mux.HandleFunc("GET /api/stats/today-sessions", h.todaySessions)
	mux.HandleFunc("GET /api/stats/pending-checkin", h.pendingCheckin)
	mux.HandleFunc("GET /api/stats/courses/{id}/attendance-rate", h.courseAttendanceRate)
	mux.HandleFunc("GET /api/stats/instructors/{id}/hours", h.instructorHours)
	mux.HandleFunc("GET /api/stats/courses/{id}/certificate-eligibility", h.certificateStats)

	// Audit logs.
	mux.HandleFunc("GET /api/audit-logs", h.listAuditLogs)

	// Certificates (结业证书).
	mux.HandleFunc("POST /api/certificates", h.generateCertificate)
	mux.HandleFunc("GET /api/certificates", h.listCertificates)
	mux.HandleFunc("GET /api/certificates/{id}", h.getCertificate)
	mux.HandleFunc("POST /api/certificates/{id}/revoke", h.revokeCertificate)
	mux.HandleFunc("GET /api/certificates/verify/{serial_no}", h.verifyCertificate)
	mux.HandleFunc("POST /api/courses/{id}/certificates/batch", h.batchGenerateCertificates)

	return chain(mux, recoverPanics, requestLog)
}

// middleware signature: receives the next handler, returns a wrapping handler.
type middleware func(http.Handler) http.Handler

// chain wraps h with the given middlewares in order.
func chain(h http.Handler, mws ...middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// recoverPanics turns a panic into a 500 and logs it.
func recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("PANIC %s %s: %v", r.Method, r.URL.Path, rec)
				http.Error(w, `{"code":5000,"message":"内部错误"}`, http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// requestLog logs each request as a structured line.
func requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rw, r)
		log.Printf("req method=%s path=%s status=%d ip=%s op=%s dur=%s",
			r.Method, r.URL.Path, rw.status, clientIP(r), r.Header.Get("X-Operator"),
			strconv.FormatFloat(time.Since(start).Seconds(), 'f', 4, 64)+"s")
	})
}

// statusWriter captures the response status code.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// clientIP extracts the caller IP, honouring X-Forwarded-For.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.Index(xff, ","); i > 0 {
			return strings.TrimSpace(xff[:i])
		}
		return strings.TrimSpace(xff)
	}
	return r.RemoteAddr
}
