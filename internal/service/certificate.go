package service

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/benzhi/training-attendance/internal/model"
)

// certAlphabet is an unambiguous base32 alphabet (no 0/O/1/I). 32 symbols divide
// 256 evenly, so rand byte % 32 has no modulo bias.
const certAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// generateSerialNo returns a fresh, unpredictable certificate number using
// crypto/rand. Uniqueness is ultimately guaranteed by the serial_no UNIQUE
// constraint; the caller retries on collision.
func generateSerialNo() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	out := make([]byte, len(b))
	for i, v := range b {
		out[i] = certAlphabet[int(v)%len(certAlphabet)]
	}
	return "CRT-" + string(out), nil
}

// isUniqueViolation reports whether err is a SQLite UNIQUE constraint failure.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func scanCertificate(s scanner) (*model.Certificate, error) {
	c := &model.Certificate{}
	err := s.Scan(&c.ID, &c.SerialNo, &c.CourseID, &c.StudentID, &c.IssueDate, &c.Grade,
		&c.Status, &c.Operator, &c.RevokeReason, &c.RevokedBy, &c.RevokedAt, &c.CreatedAt, &c.UpdatedAt)
	return c, err
}

// EligibilityError carries the reason a student is not eligible for a certificate.
type EligibilityError struct {
	Reason string
}

func (e *EligibilityError) Error() string { return e.Reason }

// IsEligibilityError reports whether err is an *EligibilityError.
func IsEligibilityError(err error) (*EligibilityError, bool) {
	var ee *EligibilityError
	if errors.As(err, &ee) {
		return ee, true
	}
	return nil, false
}

// Eligibility describes whether a student may be issued a certificate for a course.
type Eligibility struct {
	StudentID      int64   `json:"student_id"`
	CourseID       int64   `json:"course_id"`
	Eligible       bool    `json:"eligible"`
	TotalSessions  int     `json:"total_sessions"`
	Attended       int     `json:"attended"`
	AttendanceRate float64 `json:"attendance_rate"`
	HasActiveCert  bool    `json:"has_active_cert"`
	Reason         string  `json:"reason,omitempty"`
}

// eligibilityQuerier is implemented by both *sql.DB and *sql.Tx.
type eligibilityQuerier interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// ComputeEligibility evaluates certificate eligibility for one student/course.
// Eligible requires: a valid enrollment, at least one non-cancelled session, all
// non-cancelled sessions completed, and a normal/late attendance rate >= threshold.
// Missing attendance and leave/absent are treated as not-attended.
func (svc *Service) ComputeEligibility(studentID, courseID int64) (*Eligibility, error) {
	return svc.computeEligibility(svc.s.DB, studentID, courseID)
}

// computeEligibility evaluates eligibility against the snapshot owned by q.
// Certificate issuance passes its write transaction here so all qualification
// reads and the resulting insert share one atomic database operation.
func (svc *Service) computeEligibility(q eligibilityQuerier, studentID, courseID int64) (*Eligibility, error) {
	e := &Eligibility{StudentID: studentID, CourseID: courseID}

	// Enrollment must be valid (enrolled, not cancelled).
	var enrolled int
	if err := q.QueryRow(
		`SELECT COUNT(*) FROM enrollments WHERE student_id=? AND course_id=? AND status='enrolled'`,
		studentID, courseID).Scan(&enrolled); err != nil {
		return nil, err
	}
	if enrolled == 0 {
		e.Reason = "报名状态无效"
		return e, nil
	}

	// An active certificate already exists.
	var active int
	if err := q.QueryRow(
		`SELECT COUNT(*) FROM certificates WHERE student_id=? AND course_id=? AND status='active'`,
		studentID, courseID).Scan(&active); err != nil {
		return nil, err
	}
	e.HasActiveCert = active > 0

	// Non-cancelled sessions of the course.
	rows, err := q.Query(
		`SELECT id FROM sessions WHERE course_id=? AND status!='cancelled' ORDER BY id`, courseID)
	if err != nil {
		return nil, err
	}
	var sessionIDs []int64
	for rows.Next() {
		var sid int64
		if err := rows.Scan(&sid); err != nil {
			rows.Close()
			return nil, err
		}
		sessionIDs = append(sessionIDs, sid)
	}
	rows.Close()
	e.TotalSessions = len(sessionIDs)
	if e.TotalSessions == 0 {
		e.Reason = "课程无课次，不得签发"
		return e, nil
	}

	// All non-cancelled sessions must have ended (status = completed).
	var notEnded int
	if err := q.QueryRow(
		`SELECT COUNT(*) FROM sessions WHERE course_id=? AND status!='cancelled' AND status!='completed'`,
		courseID).Scan(&notEnded); err != nil {
		return nil, err
	}
	if notEnded > 0 {
		e.Reason = "课程尚未全部结束"
		return e, nil
	}

	// Count attended (normal/late) per session. Missing attendance => not attended.
	for _, sid := range sessionIDs {
		var st string
		err := q.QueryRow(
			`SELECT status FROM attendance WHERE session_id=? AND student_id=?`, sid, studentID).Scan(&st)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if st == model.AttendanceStatusNormal || st == model.AttendanceStatusLate {
			e.Attended++
		}
	}

	e.AttendanceRate = float64(e.Attended) / float64(e.TotalSessions)
	if e.AttendanceRate < svc.threshold {
		e.Reason = fmt.Sprintf("出勤率 %.0f%% 低于阈值 %.0f%%", e.AttendanceRate*100, svc.threshold*100)
		return e, nil
	}
	e.Eligible = true
	return e, nil
}

// insertCertificateTx inserts a new active certificate within tx. It regenerates
// the serial number on serial collisions and maps a duplicate-active conflict
// (same student/course already has an active cert) to ErrDuplicate.
func insertCertificateTx(tx *sql.Tx, c *model.Certificate) error {
	t := now()
	c.IssueDate = t.Format("2006-01-02")
	c.Status = model.CertStatusActive
	c.CreatedAt, c.UpdatedAt = t, t
	for attempt := 0; attempt < 5; attempt++ {
		serial, err := generateSerialNo()
		if err != nil {
			return err
		}
		c.SerialNo = serial
		res, err := tx.Exec(
			`INSERT INTO certificates(serial_no,course_id,student_id,issue_date,grade,status,operator,created_at,updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?)`,
			c.SerialNo, c.CourseID, c.StudentID, c.IssueDate, c.Grade, c.Status, c.Operator, c.CreatedAt, c.UpdatedAt)
		if err == nil {
			c.ID, _ = res.LastInsertId()
			return nil
		}
		if isUniqueViolation(err) {
			if strings.Contains(err.Error(), "serial_no") {
				continue // serial collision, regenerate and retry
			}
			return ErrDuplicate // active certificate already exists for this student/course
		}
		return err
	}
	return errors.New("生成证书编号失败")
}

// GenerateCertificate issues a single certificate if the student is eligible and
// holds no active certificate. Concurrency-safe: the partial unique index is the
// final guard, so concurrent callers see at most one succeed and the rest ErrDuplicate.
func (svc *Service) GenerateCertificate(studentID, courseID int64, grade, operator string) (*model.Certificate, error) {
	cert := &model.Certificate{CourseID: courseID, StudentID: studentID, Grade: strings.TrimSpace(grade), Operator: operator}
	err := svc.s.InTx(func(tx *sql.Tx) error {
		// Acquire the SQLite writer lock before computing eligibility. A
		// concurrent attendance correction or enrollment cancellation must then
		// commit wholly before this snapshot or wait until issuance finishes.
		res, err := tx.Exec(
			`UPDATE courses SET updated_at=updated_at WHERE id=? AND deleted_at IS NULL`, courseID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		elig, err := svc.computeEligibility(tx, studentID, courseID)
		if err != nil {
			return err
		}
		if !elig.Eligible {
			return &EligibilityError{Reason: elig.Reason}
		}
		if elig.HasActiveCert {
			return ErrDuplicate
		}
		if err := insertCertificateTx(tx, cert); err != nil {
			return err
		}
		return auditLog(tx, "certificate_issue", "certificate", cert.ID, operator,
			fmt.Sprintf("course=%d student=%d serial=%s", courseID, studentID, cert.SerialNo))
	})
	if err != nil {
		return nil, err
	}
	return cert, nil
}

// BatchCertResult summarises a batch certificate generation run.
type BatchCertResult struct {
	CourseID       int64                `json:"course_id"`
	GeneratedCount int                  `json:"generated_count"`
	Generated      []*model.Certificate `json:"generated"`
	Skipped        int                  `json:"skipped"`
	Failed         []int64              `json:"failed,omitempty"`
}

// BatchGenerateCertificates issues certificates for every eligible student in a
// course who does not already hold an active one. Students that are ineligible or
// already issued are skipped; the run is best-effort across the enrollment list.
func (svc *Service) BatchGenerateCertificates(courseID int64, grade, operator string) (*BatchCertResult, error) {
	if _, err := svc.GetCourse(courseID); err != nil {
		return nil, err
	}
	rows, err := svc.s.DB.Query(
		`SELECT student_id FROM enrollments WHERE course_id=? AND status='enrolled' ORDER BY student_id`, courseID)
	if err != nil {
		return nil, err
	}
	var students []int64
	for rows.Next() {
		var sid int64
		if err := rows.Scan(&sid); err != nil {
			rows.Close()
			return nil, err
		}
		students = append(students, sid)
	}
	rows.Close()

	res := &BatchCertResult{CourseID: courseID}
	for _, sid := range students {
		cert, err := svc.GenerateCertificate(sid, courseID, grade, operator)
		if err == nil {
			res.Generated = append(res.Generated, cert)
			continue
		}
		if errors.Is(err, ErrDuplicate) {
			res.Skipped++
			continue
		}
		if _, ok := IsEligibilityError(err); ok {
			res.Skipped++
			continue
		}
		res.Failed = append(res.Failed, sid)
	}
	res.GeneratedCount = len(res.Generated)
	return res, nil
}

// GetCertificate returns a certificate by id.
func (svc *Service) GetCertificate(id int64) (*model.Certificate, error) {
	c, err := scanCertificate(svc.s.DB.QueryRow(`SELECT `+certCols+` FROM certificates WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

// CertificateVerification is a privacy-safe public view of a certificate.
// It intentionally omits student phone/email and internal operator fields.
type CertificateVerification struct {
	SerialNo    string     `json:"serial_no"`
	CourseTitle string     `json:"course_title"`
	StudentName string     `json:"student_name"`
	IssueDate   string     `json:"issue_date"`
	Grade       string     `json:"grade"`
	Status      string     `json:"status"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

// VerifyCertificate returns a public verification view by certificate number.
// Returns ErrNotFound when the serial does not exist.
func (svc *Service) VerifyCertificate(serialNo string) (*CertificateVerification, error) {
	c, err := scanCertificate(svc.s.DB.QueryRow(
		`SELECT `+certCols+` FROM certificates WHERE serial_no=?`, serialNo))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	ver := &CertificateVerification{
		SerialNo:  c.SerialNo,
		IssueDate: c.IssueDate,
		Grade:     c.Grade,
		Status:    c.Status,
	}
	var title, name string
	_ = svc.s.DB.QueryRow(`SELECT title FROM courses WHERE id=?`, c.CourseID).Scan(&title)
	ver.CourseTitle = title
	_ = svc.s.DB.QueryRow(`SELECT name FROM students WHERE id=?`, c.StudentID).Scan(&name)
	ver.StudentName = name
	if c.Status == model.CertStatusRevoked {
		ver.RevokedAt = c.RevokedAt
	}
	return ver, nil
}

// RevokeCertificate invalidates a certificate. A reason is mandatory; the
// revoker, time and reason are recorded in the audit log. The revoked record is
// retained permanently so a fresh active certificate may be issued later.
func (svc *Service) RevokeCertificate(id int64, reason, operator string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return fieldErr(map[string]string{"reason": "作废原因必填"})
	}
	c, err := svc.GetCertificate(id)
	if err != nil {
		return err
	}
	if c.Status == model.CertStatusRevoked {
		return ErrDuplicate
	}
	t := now()
	return svc.s.InTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(
			`UPDATE certificates SET status=?,revoke_reason=?,revoked_by=?,revoked_at=?,updated_at=? WHERE id=? AND status='active'`,
			model.CertStatusRevoked, reason, operator, t, t, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrDuplicate
		}
		return auditLog(tx, "certificate_revoke", "certificate", id, operator,
			fmt.Sprintf("serial=%s reason=%q", c.SerialNo, reason))
	})
}

// ListCertificates returns paginated certificates filterable by course/student/status.
func (svc *Service) ListCertificates(courseID, studentID int64, status string, page, size int) (*model.Page[*model.Certificate], error) {
	page, size = clampPage(page, size)
	where, args := "1=1", []any{}
	if courseID > 0 {
		where, args = where+" AND course_id=?", append(args, courseID)
	}
	if studentID > 0 {
		where, args = where+" AND student_id=?", append(args, studentID)
	}
	if status != "" {
		where, args = where+" AND status=?", append(args, status)
	}
	return listPage(svc.s.DB, "certificates", certCols, where, "ORDER BY id DESC", args, page, size, scanCertificate)
}

// CertStats summarises certificate eligibility for a course.
type CertStats struct {
	CourseID    int64         `json:"course_id"`
	Enrolled    int           `json:"enrolled"`
	Eligible    int           `json:"eligible"`
	NotEligible int           `json:"not_eligible"`
	Issued      int           `json:"issued"`
	Revoked     int           `json:"revoked"`
	Threshold   float64       `json:"threshold"`
	Students    []Eligibility `json:"students"`
}

// CertificateStats computes per-course certificate eligibility statistics.
func (svc *Service) CertificateStats(courseID int64) (*CertStats, error) {
	if _, err := svc.GetCourse(courseID); err != nil {
		return nil, err
	}
	stats := &CertStats{CourseID: courseID, Threshold: svc.threshold}
	rows, err := svc.s.DB.Query(
		`SELECT student_id FROM enrollments WHERE course_id=? AND status='enrolled' ORDER BY student_id`, courseID)
	if err != nil {
		return nil, err
	}
	var students []int64
	for rows.Next() {
		var sid int64
		if err := rows.Scan(&sid); err != nil {
			rows.Close()
			return nil, err
		}
		students = append(students, sid)
	}
	rows.Close()
	stats.Enrolled = len(students)
	for _, sid := range students {
		e, err := svc.ComputeEligibility(sid, courseID)
		if err != nil {
			return nil, err
		}
		stats.Students = append(stats.Students, *e)
		if e.Eligible {
			stats.Eligible++
		} else {
			stats.NotEligible++
		}
	}
	if err := svc.s.DB.QueryRow(
		`SELECT COUNT(*) FROM certificates WHERE course_id=? AND status='active'`, courseID).Scan(&stats.Issued); err != nil {
		return nil, err
	}
	if err := svc.s.DB.QueryRow(
		`SELECT COUNT(*) FROM certificates WHERE course_id=? AND status='revoked'`, courseID).Scan(&stats.Revoked); err != nil {
		return nil, err
	}
	return stats, nil
}
