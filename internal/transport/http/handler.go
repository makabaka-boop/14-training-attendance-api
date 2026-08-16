package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/benzhi/training-attendance/internal/service"
	"github.com/benzhi/training-attendance/pkg/response"
)

// Handler bundles the service reference and serves all HTTP routes.
type Handler struct {
	svc *service.Service
}

func NewHandler(svc *service.Service) *Handler { return &Handler{svc: svc} }

// operator reads the acting operator from the X-Operator header (default "system").
func operator(r *http.Request) string {
	if op := strings.TrimSpace(r.Header.Get("X-Operator")); op != "" {
		return op
	}
	return "system"
}

// decode parses a JSON body into dst; on failure it writes a validation error.
func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		return true
	}
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		response.WriteError(w, response.ValidationError(map[string]string{"body": "请求体格式错误: " + err.Error()}))
		return false
	}
	return true
}

// decodeOptional parses a JSON body into dst, tolerating an empty body.
func decodeOptional(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil || r.ContentLength == 0 {
		return true
	}
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}
		response.WriteError(w, response.ValidationError(map[string]string{"body": "请求体格式错误: " + err.Error()}))
		return false
	}
	return true
}

// writeOrErr writes data on success or a mapped error otherwise.
func writeOrErr(w http.ResponseWriter, data any, err error) {
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusOK, data)
}

func (h *Handler) createStudent(w http.ResponseWriter, r *http.Request) {
	var req studentReq
	if !decode(w, r, &req) {
		return
	}
	st := req.toModel(0)
	if err := h.svc.CreateStudent(st); err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusCreated, st)
}

func (h *Handler) getStudent(w http.ResponseWriter, r *http.Request) {
	st, err := h.svc.GetStudent(atoi64(r.PathValue("id")))
	writeOrErr(w, st, err)
}

func (h *Handler) updateStudent(w http.ResponseWriter, r *http.Request) {
	var req studentReq
	if !decode(w, r, &req) {
		return
	}
	st := req.toModel(atoi64(r.PathValue("id")))
	if err := h.svc.UpdateStudent(st); err != nil {
		writeSvcErr(w, err)
		return
	}
	st, _ = h.svc.GetStudent(st.ID)
	response.Write(w, http.StatusOK, st)
}

func (h *Handler) deleteStudent(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteStudent(atoi64(r.PathValue("id"))); err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusOK, map[string]any{"deleted": true})
}

func (h *Handler) listStudents(w http.ResponseWriter, r *http.Request) {
	page, size := paging(r)
	res, err := h.svc.ListStudents(page, size, r.URL.Query().Get("keyword"))
	writeOrErr(w, res, err)
}

func (h *Handler) createInstructor(w http.ResponseWriter, r *http.Request) {
	var req instructorReq
	if !decode(w, r, &req) {
		return
	}
	in := req.toModel(0)
	if err := h.svc.CreateInstructor(in); err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusCreated, in)
}

func (h *Handler) getInstructor(w http.ResponseWriter, r *http.Request) {
	in, err := h.svc.GetInstructor(atoi64(r.PathValue("id")))
	writeOrErr(w, in, err)
}

func (h *Handler) updateInstructor(w http.ResponseWriter, r *http.Request) {
	var req instructorReq
	if !decode(w, r, &req) {
		return
	}
	in := req.toModel(atoi64(r.PathValue("id")))
	if err := h.svc.UpdateInstructor(in); err != nil {
		writeSvcErr(w, err)
		return
	}
	in, _ = h.svc.GetInstructor(in.ID)
	response.Write(w, http.StatusOK, in)
}

func (h *Handler) deleteInstructor(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteInstructor(atoi64(r.PathValue("id"))); err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusOK, map[string]any{"deleted": true})
}

func (h *Handler) listInstructors(w http.ResponseWriter, r *http.Request) {
	page, size := paging(r)
	res, err := h.svc.ListInstructors(page, size, r.URL.Query().Get("keyword"))
	writeOrErr(w, res, err)
}

func (h *Handler) listCategories(w http.ResponseWriter, r *http.Request) {
	res, err := h.svc.ListCategories()
	writeOrErr(w, res, err)
}

func (h *Handler) createCourse(w http.ResponseWriter, r *http.Request) {
	var req courseReq
	if !decode(w, r, &req) {
		return
	}
	c := req.toModel(0)
	if err := h.svc.CreateCourse(c); err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusCreated, c)
}

func (h *Handler) getCourse(w http.ResponseWriter, r *http.Request) {
	c, err := h.svc.GetCourse(atoi64(r.PathValue("id")))
	writeOrErr(w, c, err)
}

func (h *Handler) updateCourse(w http.ResponseWriter, r *http.Request) {
	var req courseReq
	if !decode(w, r, &req) {
		return
	}
	c := req.toModel(atoi64(r.PathValue("id")))
	if err := h.svc.UpdateCourse(c); err != nil {
		writeSvcErr(w, err)
		return
	}
	c, _ = h.svc.GetCourse(c.ID)
	response.Write(w, http.StatusOK, c)
}

func (h *Handler) archiveCourse(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.ArchiveCourse(atoi64(r.PathValue("id"))); err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusOK, map[string]any{"archived": true})
}

func (h *Handler) deleteCourse(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteCourse(atoi64(r.PathValue("id"))); err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusOK, map[string]any{"deleted": true})
}

func (h *Handler) listCourses(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, size := paging(r)
	f := service.CourseFilter{
		Keyword: q.Get("keyword"), InstructorID: atoi64(q.Get("instructor_id")),
		StartDate: q.Get("start_date"), EndDate: q.Get("end_date"), Status: q.Get("status"),
	}
	res, err := h.svc.ListCourses(f, page, size)
	writeOrErr(w, res, err)
}

func (h *Handler) createSession(w http.ResponseWriter, r *http.Request) {
	var req sessionReq
	if !decode(w, r, &req) {
		return
	}
	ss := req.toModel(0, atoi64(r.PathValue("id")))
	if err := h.svc.CreateSession(ss); err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusCreated, ss)
}

func (h *Handler) getSession(w http.ResponseWriter, r *http.Request) {
	ss, err := h.svc.GetSession(atoi64(r.PathValue("id")))
	writeOrErr(w, ss, err)
}

func (h *Handler) updateSession(w http.ResponseWriter, r *http.Request) {
	var req sessionReq
	if !decode(w, r, &req) {
		return
	}
	ss := req.toModel(atoi64(r.PathValue("id")), 0)
	if err := h.svc.UpdateSession(ss); err != nil {
		writeSvcErr(w, err)
		return
	}
	ss, _ = h.svc.GetSession(ss.ID)
	response.Write(w, http.StatusOK, ss)
}

func (h *Handler) completeSession(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.CompleteSession(atoi64(r.PathValue("id"))); err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusOK, map[string]any{"completed": true})
}

func (h *Handler) listSessions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, size := paging(r)
	f := service.SessionFilter{
		Keyword: q.Get("keyword"), InstructorID: atoi64(q.Get("instructor_id")),
		CourseID: atoi64(q.Get("course_id")), StartDate: q.Get("start_date"),
		EndDate: q.Get("end_date"), Status: q.Get("status"),
	}
	res, err := h.svc.ListSessions(f, page, size)
	writeOrErr(w, res, err)
}

func (h *Handler) createEnrollment(w http.ResponseWriter, r *http.Request) {
	var req enrollmentReq
	if !decode(w, r, &req) {
		return
	}
	e := req.toModel()
	if err := h.svc.CreateEnrollment(e, operator(r)); err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusCreated, e)
}

func (h *Handler) getEnrollment(w http.ResponseWriter, r *http.Request) {
	e, err := h.svc.GetEnrollment(atoi64(r.PathValue("id")))
	writeOrErr(w, e, err)
}

func (h *Handler) cancelEnrollment(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.CancelEnrollment(atoi64(r.PathValue("id")), operator(r)); err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusOK, map[string]any{"cancelled": true})
}

func (h *Handler) listEnrollments(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, size := paging(r)
	res, err := h.svc.ListEnrollments(atoi64(q.Get("student_id")), atoi64(q.Get("course_id")), q.Get("status"), page, size)
	writeOrErr(w, res, err)
}

func (h *Handler) recordAttendance(w http.ResponseWriter, r *http.Request) {
	var req attendanceReq
	if !decode(w, r, &req) {
		return
	}
	a := req.toModel(atoi64(r.PathValue("id")))
	if err := h.svc.RecordAttendance(a, operator(r)); err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusCreated, a)
}

func (h *Handler) correctAttendance(w http.ResponseWriter, r *http.Request) {
	var req correctAttendanceReq
	if !decode(w, r, &req) {
		return
	}
	err := h.svc.CorrectAttendance(atoi64(r.PathValue("id")), atoi64(r.PathValue("student_id")), req.Status, req.Reason, operator(r))
	writeOrErr(w, map[string]any{"corrected": true}, err)
}

func (h *Handler) batchAbsent(w http.ResponseWriter, r *http.Request) {
	n, err := h.svc.BatchAbsent(atoi64(r.PathValue("id")), operator(r))
	writeOrErr(w, map[string]any{"marked_absent": n}, err)
}

func (h *Handler) listAttendance(w http.ResponseWriter, r *http.Request) {
	res, err := h.svc.ListAttendance(atoi64(r.PathValue("id")))
	writeOrErr(w, res, err)
}

func (h *Handler) todaySessions(w http.ResponseWriter, r *http.Request) {
	res, err := h.svc.TodaySessions()
	writeOrErr(w, res, err)
}

func (h *Handler) pendingCheckin(w http.ResponseWriter, r *http.Request) {
	res, err := h.svc.PendingCheckin()
	writeOrErr(w, res, err)
}

func (h *Handler) courseAttendanceRate(w http.ResponseWriter, r *http.Request) {
	res, err := h.svc.CourseAttendanceRate(atoi64(r.PathValue("id")))
	writeOrErr(w, res, err)
}

func (h *Handler) instructorHours(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	res, err := h.svc.InstructorHours(atoi64(r.PathValue("id")), q.Get("start_date"), q.Get("end_date"))
	writeOrErr(w, res, err)
}

func (h *Handler) listAuditLogs(w http.ResponseWriter, r *http.Request) {
	page, size := paging(r)
	res, err := h.svc.ListAuditLogs(page, size)
	writeOrErr(w, res, err)
}

func (h *Handler) health(w http.ResponseWriter, r *http.Request) {
	response.Write(w, http.StatusOK, map[string]any{
		"status": "ok", "time": time.Now().UTC().Format(time.RFC3339), "service": "training-attendance",
	})
}

// ----------------------------- Certificates -----------------------------

func (h *Handler) generateCertificate(w http.ResponseWriter, r *http.Request) {
	var req generateCertReq
	if !decode(w, r, &req) {
		return
	}
	cert, err := h.svc.GenerateCertificate(req.StudentID, req.CourseID, req.Grade, operator(r))
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusCreated, cert)
}

func (h *Handler) batchGenerateCertificates(w http.ResponseWriter, r *http.Request) {
	var req batchCertReq
	if !decodeOptional(w, r, &req) {
		return
	}
	res, err := h.svc.BatchGenerateCertificates(atoi64(r.PathValue("id")), req.Grade, operator(r))
	writeOrErr(w, res, err)
}

func (h *Handler) getCertificate(w http.ResponseWriter, r *http.Request) {
	c, err := h.svc.GetCertificate(atoi64(r.PathValue("id")))
	writeOrErr(w, c, err)
}

func (h *Handler) listCertificates(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, size := paging(r)
	res, err := h.svc.ListCertificates(atoi64(q.Get("course_id")), atoi64(q.Get("student_id")), q.Get("status"), page, size)
	writeOrErr(w, res, err)
}

func (h *Handler) revokeCertificate(w http.ResponseWriter, r *http.Request) {
	var req revokeCertReq
	if !decode(w, r, &req) {
		return
	}
	if err := h.svc.RevokeCertificate(atoi64(r.PathValue("id")), req.Reason, operator(r)); err != nil {
		writeSvcErr(w, err)
		return
	}
	response.Write(w, http.StatusOK, map[string]any{"revoked": true})
}

func (h *Handler) verifyCertificate(w http.ResponseWriter, r *http.Request) {
	serial := r.PathValue("serial_no")
	if strings.TrimSpace(serial) == "" {
		writeSvcErr(w, service.ErrNotFound)
		return
	}
	ver, err := h.svc.VerifyCertificate(serial)
	writeOrErr(w, ver, err)
}

func (h *Handler) certificateStats(w http.ResponseWriter, r *http.Request) {
	res, err := h.svc.CertificateStats(atoi64(r.PathValue("id")))
	writeOrErr(w, res, err)
}

// writeSvcErr maps a service error to the unified response error.
func writeSvcErr(w http.ResponseWriter, err error) {
	if fe, ok := service.IsFieldError(err); ok {
		response.WriteError(w, response.ValidationError(fe.Fields))
		return
	}
	if ee, ok := service.IsEligibilityError(err); ok {
		response.WriteError(w, response.NewError(response.CodeBusiness, http.StatusBadRequest, ee.Reason))
		return
	}
	cases := []struct {
		match error
		code  int
	}{
		{service.ErrNotFound, response.CodeNotFound},
		{service.ErrStudentInvalid, response.CodeBusiness},
		{service.ErrInstructorOff, response.CodeBusiness},
		{service.ErrDuplicate, response.CodeConflict},
		{service.ErrCourseFull, response.CodeConflict},
		{service.ErrOverlap, response.CodeConflict},
		{service.ErrCancelTooLate, response.CodeBusiness},
		{service.ErrCheckInTooEarly, response.CodeBusiness},
		{service.ErrCorrectionNeed, response.CodeBusiness},
		{service.ErrNotEnded, response.CodeBusiness},
		{service.ErrBadDateRange, response.CodeDateRange},
	}
	for _, c := range cases {
		if errorsIs(err, c.match) {
			response.WriteError(w, response.NewError(c.code, httpStatus(c.code), err.Error()))
			return
		}
	}
	if s := err.Error(); isPlainValidation(s) {
		response.WriteError(w, response.NewError(response.CodeValidation, http.StatusBadRequest, s))
		return
	}
	response.WriteError(w, response.NewError(response.CodeInternal, http.StatusInternalServerError, err.Error()))
}

func httpStatus(code int) int {
	switch code {
	case response.CodeNotFound:
		return http.StatusNotFound
	case response.CodeConflict:
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

func errorsIs(err, target error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, target) {
		return true
	}
	return err.Error() == target.Error()
}

// isPlainValidation reports whether the message looks like a field validation hint.
func isPlainValidation(s string) bool {
	for _, hint := range []string{"必填", "无效", "之间", "晚于", "范围内", "已归档", "姓名"} {
		if strings.Contains(s, hint) {
			return true
		}
	}
	return false
}
