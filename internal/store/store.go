// Package store provides the SQLite persistence layer with auto table creation.
package store

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps the SQLite database handle.
type Store struct {
	DB *sql.DB
}

// Open opens (or creates) the SQLite database at path and runs migrations.
func Open(path string) (*Store, error) {
	// _pragma: enforce foreign keys and a busy timeout for concurrent reads.
	dsn := fmt.Sprintf("%s?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// modernc.org/sqlite is pure-Go; a single writer connection avoids SQLITE_BUSY.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	s := &Store{DB: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// migrate creates all tables if missing (auto table creation).
func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS students(id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, phone TEXT DEFAULT '', email TEXT DEFAULT '', status TEXT NOT NULL DEFAULT 'active', created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL, deleted_at DATETIME)`,
		`CREATE TABLE IF NOT EXISTS instructors(id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, phone TEXT DEFAULT '', email TEXT DEFAULT '', enabled INTEGER NOT NULL DEFAULT 1, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS course_categories(id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, created_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS courses(id INTEGER PRIMARY KEY AUTOINCREMENT, title TEXT NOT NULL, category_id INTEGER, description TEXT DEFAULT '', instructor_id INTEGER NOT NULL, capacity INTEGER NOT NULL, start_date TEXT NOT NULL, end_date TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'planned', created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL, deleted_at DATETIME)`,
		`CREATE TABLE IF NOT EXISTS sessions(id INTEGER PRIMARY KEY AUTOINCREMENT, course_id INTEGER NOT NULL, instructor_id INTEGER NOT NULL, title TEXT NOT NULL, start_time DATETIME NOT NULL, end_time DATETIME NOT NULL, location TEXT DEFAULT '', status TEXT NOT NULL DEFAULT 'scheduled', created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS enrollments(id INTEGER PRIMARY KEY AUTOINCREMENT, student_id INTEGER NOT NULL, course_id INTEGER NOT NULL, status TEXT NOT NULL DEFAULT 'enrolled', operator TEXT DEFAULT '', enrolled_at DATETIME NOT NULL, cancelled_at DATETIME, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS attendance(id INTEGER PRIMARY KEY AUTOINCREMENT, session_id INTEGER NOT NULL, student_id INTEGER NOT NULL, status TEXT NOT NULL, check_in_time DATETIME, reason TEXT DEFAULT '', operator TEXT DEFAULT '', created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL, UNIQUE(session_id, student_id))`,
		`CREATE TABLE IF NOT EXISTS audit_logs(id INTEGER PRIMARY KEY AUTOINCREMENT, action TEXT NOT NULL, entity_type TEXT NOT NULL, entity_id INTEGER NOT NULL, operator TEXT DEFAULT '', detail TEXT DEFAULT '', created_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS certificates(id INTEGER PRIMARY KEY AUTOINCREMENT, serial_no TEXT NOT NULL UNIQUE, course_id INTEGER NOT NULL, student_id INTEGER NOT NULL, issue_date TEXT NOT NULL, grade TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active', operator TEXT NOT NULL DEFAULT '', revoke_reason TEXT NOT NULL DEFAULT '', revoked_by TEXT NOT NULL DEFAULT '', revoked_at DATETIME, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_courses_status ON courses(status)`,
		`CREATE INDEX IF NOT EXISTS idx_courses_instructor ON courses(instructor_id)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_instructor ON sessions(instructor_id)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_course ON sessions(course_id)`,
		`CREATE INDEX IF NOT EXISTS idx_enrollments_student ON enrollments(student_id)`,
		`CREATE INDEX IF NOT EXISTS idx_enrollments_course ON enrollments(course_id)`,
		`CREATE INDEX IF NOT EXISTS idx_attendance_session ON attendance(session_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cert_course ON certificates(course_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cert_student ON certificates(student_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cert_serial ON certificates(serial_no)`,
		// Partial unique index: at most one ACTIVE certificate per (student, course).
		// Revoked records are excluded, so a new active one may be issued after revocation.
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_cert_active_unique ON certificates(student_id, course_id) WHERE status='active'`,
	}
	for _, q := range stmts {
		if _, err := s.DB.Exec(q); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	return nil
}

// SeedCategories inserts sample course categories if the table is empty.
func (s *Store) SeedCategories() error {
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM course_categories`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	now := time.Now().UTC()
	cats := []string{"编程开发", "数据分析", "设计创意", "职业素养", "语言培训", "项目管理"}
	for _, c := range cats {
		if _, err := s.DB.Exec(`INSERT INTO course_categories(name, created_at) VALUES(?, ?)`, c, now); err != nil {
			return err
		}
	}
	return nil
}

// InTx runs fn inside a single transaction.
func (s *Store) InTx(fn func(*sql.Tx) error) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
