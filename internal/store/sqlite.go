package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"pal/internal/models"

	_ "modernc.org/sqlite"
)

var (
	ErrBookExists             = errors.New("book already exists")
	ErrInvalidReadingStatus   = errors.New("invalid reading status")
	ErrInvalidReadingProgress = errors.New("invalid reading progress")
	ErrInvalidReadingDates    = errors.New("invalid reading dates")
	ErrGenreNotFound          = errors.New("genre not found")
	ErrInvalidPalOrder        = errors.New("invalid PAL order")
)

type bookColumn struct {
	name       string
	definition string
}

type Store struct {
	db *sql.DB
}

func New(db *sql.DB) *Store {
	return &Store{db: db}
}

func (s *Store) Init(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS genres (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL UNIQUE
		)
	`); err != nil {
		return err
	}
	for _, name := range models.DefaultGenres {
		if _, err := s.db.ExecContext(ctx, `
			INSERT INTO genres (name) VALUES (?) ON CONFLICT(name) DO NOTHING
		`, name); err != nil {
			return err
		}
	}

	if _, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS books (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			openlibrary_edition_id TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL,
			author TEXT NOT NULL,
			cover_url TEXT NOT NULL DEFAULT '',
			is_next_pal INTEGER NOT NULL DEFAULT 0,
			reading_status TEXT NOT NULL DEFAULT 'to_read',
			genre_id INTEGER REFERENCES genres(id) ON DELETE SET NULL,
			total_pages INTEGER CHECK (total_pages IS NULL OR total_pages > 0),
			pages_read INTEGER NOT NULL DEFAULT 0 CHECK (pages_read >= 0),
			started_at DATETIME,
			finished_at DATETIME,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`); err != nil {
		return err
	}

	if err := s.ensureBookColumns(ctx); err != nil {
		return err
	}

	_, err := s.db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS books_isbn_unique ON books(isbn) WHERE isbn <> ''`)
	return err
}

func (s *Store) ensureBookColumns(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `PRAGMA table_info(books)`)
	if err != nil {
		return err
	}
	defer rows.Close()

	columns := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, columnType string
		var notNull, primaryKey int
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return err
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	for _, column := range []bookColumn{
		{name: "isbn", definition: "TEXT NOT NULL DEFAULT ''"},
		{name: "total_pages", definition: "INTEGER CHECK (total_pages IS NULL OR total_pages > 0)"},
		{name: "pages_read", definition: "INTEGER NOT NULL DEFAULT 0 CHECK (pages_read >= 0)"},
		{name: "pal_order", definition: "INTEGER"},
		{name: "started_at", definition: "DATETIME"},
		{name: "finished_at", definition: "DATETIME"},
	} {
		if columns[column.name] {
			continue
		}
		if _, err := s.db.ExecContext(ctx, "ALTER TABLE books ADD COLUMN "+column.name+" "+column.definition); err != nil {
			return err
		}
	}
	if !columns["pal_order"] {
		_, err := s.db.ExecContext(ctx, `
			UPDATE books AS book
			SET pal_order = (
				SELECT COUNT(*) - 1
				FROM books AS previous
				WHERE previous.is_next_pal = 1
					AND (previous.created_at < book.created_at OR
						(previous.created_at = book.created_at AND previous.id <= book.id))
			)
			WHERE book.is_next_pal = 1
		`)
		if err != nil {
			return err
		}
	}

	return nil
}

func (s *Store) CreateBook(ctx context.Context, book models.Book) (models.Book, error) {
	const query = `
		INSERT INTO books (openlibrary_edition_id, isbn, title, author, cover_url, total_pages)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT DO NOTHING
		RETURNING id, openlibrary_edition_id, isbn, title, author, cover_url, is_next_pal, reading_status, genre_id, total_pages, pages_read, pal_order, created_at, started_at, finished_at
	`

	var totalPages any
	if book.TotalPages != nil {
		totalPages = *book.TotalPages
	}

	var created models.Book
	var genreID, storedTotalPages sql.NullInt64
	var storedPalOrder sql.NullInt64
	var startedAt, finishedAt sql.NullString
	err := s.db.QueryRowContext(ctx, query,
		book.OpenLibraryEditionID,
		models.NormalizeISBN(book.ISBN),
		book.Title,
		book.Author,
		book.CoverURL,
		totalPages,
	).Scan(
		&created.ID,
		&created.OpenLibraryEditionID,
		&created.ISBN,
		&created.Title,
		&created.Author,
		&created.CoverURL,
		&created.IsNextPal,
		&created.ReadingStatus,
		&genreID,
		&storedTotalPages,
		&created.PagesRead,
		&storedPalOrder,
		&created.CreatedAt,
		&startedAt,
		&finishedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return models.Book{}, ErrBookExists
	}
	created.GenreID = nullableID(genreID)
	created.PalOrder = nullableInt(storedPalOrder)
	created.TotalPages = nullableInt(storedTotalPages)
	created.StartedAt = nullableDate(startedAt)
	created.FinishedAt = nullableDate(finishedAt)
	return created, err
}

func (s *Store) BooksMissingISBN(ctx context.Context) ([]models.Book, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, openlibrary_edition_id FROM books WHERE isbn = '' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var books []models.Book
	for rows.Next() {
		var book models.Book
		if err := rows.Scan(&book.ID, &book.OpenLibraryEditionID); err != nil {
			return nil, err
		}
		books = append(books, book)
	}
	return books, rows.Err()
}

func (s *Store) UpdateMissingISBN(ctx context.Context, id int64, isbn string) (bool, error) {
	isbn = models.NormalizeISBN(isbn)
	if isbn == "" {
		return false, nil
	}
	result, err := s.db.ExecContext(ctx, `UPDATE OR IGNORE books SET isbn = ? WHERE id = ? AND isbn = ''`, isbn, id)
	if err != nil {
		return false, err
	}
	updated, err := result.RowsAffected()
	return updated > 0, err
}

func (s *Store) ListBooks(ctx context.Context) ([]models.Book, error) {
	return s.ListBooksFiltered(ctx, nil, "")
}
func (s *Store) SearchBooksByTitle(ctx context.Context, query string) ([]models.Book, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT b.id, b.openlibrary_edition_id, b.isbn, b.title, b.author, b.cover_url,
			b.is_next_pal, b.reading_status, g.id, g.name, b.total_pages, b.pages_read, b.pal_order, b.created_at, b.started_at, b.finished_at
		FROM books b
		LEFT JOIN genres g ON g.id = b.genre_id
		WHERE LOWER(b.title) LIKE '%' || LOWER(?) || '%'
		ORDER BY LOWER(b.title) COLLATE NOCASE ASC, b.id ASC
		LIMIT 10
	`, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	books := make([]models.Book, 0)
	for rows.Next() {
		book, err := scanBook(rows)
		if err != nil {
			return nil, err
		}
		books = append(books, book)
	}
	return books, rows.Err()
}

func (s *Store) SearchBooksByISBN(ctx context.Context, isbn string) ([]models.Book, error) {
	isbn = models.NormalizeISBN(isbn)
	if isbn == "" {
		return nil, nil
	}
	row := s.db.QueryRowContext(ctx, `
		SELECT b.id, b.openlibrary_edition_id, b.isbn, b.title, b.author, b.cover_url,
			b.is_next_pal, b.reading_status, g.id, g.name, b.total_pages, b.pages_read, b.pal_order, b.created_at, b.started_at, b.finished_at
		FROM books b
		LEFT JOIN genres g ON g.id = b.genre_id
		WHERE b.isbn = ?
	`, isbn)
	book, err := scanBook(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return []models.Book{book}, nil
}

func (s *Store) ListBooksFiltered(ctx context.Context, genreID *int64, status models.ReadingStatus) ([]models.Book, error) {
	return s.SearchBooksFiltered(ctx, genreID, status, "")
}

func (s *Store) SearchBooksFiltered(ctx context.Context, genreID *int64, status models.ReadingStatus, query string) ([]models.Book, error) {
	if status != "" && !models.IsValidReadingStatus(status) {
		return nil, ErrInvalidReadingStatus
	}

	var genreFilter int64
	if genreID != nil {
		genreFilter = *genreID
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT b.id, b.openlibrary_edition_id, b.isbn, b.title, b.author, b.cover_url,
			b.is_next_pal, b.reading_status, g.id, g.name, b.total_pages, b.pages_read, b.pal_order, b.created_at, b.started_at, b.finished_at
		FROM books b
		LEFT JOIN genres g ON g.id = b.genre_id
		WHERE (? = 0 OR b.genre_id = ?)
			AND (? = '' OR b.reading_status = ?)
			AND (? = '' OR INSTR(LOWER(b.title), LOWER(?)) > 0 OR INSTR(LOWER(b.author), LOWER(?)) > 0)
		ORDER BY LOWER(b.title) COLLATE NOCASE ASC,
			b.id ASC
	`, genreFilter, genreFilter, status, status, query, query, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	books := make([]models.Book, 0)
	for rows.Next() {
		book, err := scanBook(rows)
		if err != nil {
			return nil, err
		}
		books = append(books, book)
	}
	return books, rows.Err()
}

func (s *Store) ListGenres(ctx context.Context) ([]models.Genre, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT g.id, g.name, COUNT(b.id)
		FROM genres g
		LEFT JOIN books b ON b.genre_id = g.id
		GROUP BY g.id, g.name
		ORDER BY g.name
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	genres := make([]models.Genre, 0, len(models.DefaultGenres))
	for rows.Next() {
		var genre models.Genre
		if err := rows.Scan(&genre.ID, &genre.Name, &genre.Count); err != nil {
			return nil, err
		}
		genres = append(genres, genre)
	}
	return genres, rows.Err()
}

func (s *Store) ToggleNextPal(ctx context.Context, id int64) (models.Book, error) {
	const query = `
		UPDATE books
		SET is_next_pal = CASE is_next_pal WHEN 1 THEN 0 ELSE 1 END,
			pal_order = CASE WHEN is_next_pal = 1 THEN NULL
				ELSE (SELECT COALESCE(MAX(pal_order), -1) + 1 FROM books WHERE is_next_pal = 1)
			END
		WHERE id = ?
		RETURNING id, openlibrary_edition_id, isbn, title, author, cover_url, is_next_pal, reading_status, genre_id, total_pages, pages_read, pal_order, created_at, started_at, finished_at
	`

	var book models.Book
	var genreID, totalPages, palOrder sql.NullInt64
	var startedAt, finishedAt sql.NullString
	err := s.db.QueryRowContext(ctx, query, id).Scan(
		&book.ID,
		&book.OpenLibraryEditionID,
		&book.ISBN,
		&book.Title,
		&book.Author,
		&book.CoverURL,
		&book.IsNextPal,
		&book.ReadingStatus,
		&genreID,
		&totalPages,
		&book.PagesRead,
		&palOrder,
		&book.CreatedAt,
		&startedAt,
		&finishedAt,
	)
	book.GenreID = nullableID(genreID)
	book.PalOrder = nullableInt(palOrder)
	book.TotalPages = nullableInt(totalPages)
	book.StartedAt = nullableDate(startedAt)
	book.FinishedAt = nullableDate(finishedAt)
	return book, err
}

func (s *Store) UpdateReadingStatus(ctx context.Context, id int64, status models.ReadingStatus) (models.Book, error) {
	if !models.IsValidReadingStatus(status) {
		return models.Book{}, ErrInvalidReadingStatus
	}

	const query = `
		UPDATE books
		SET reading_status = ?,
			is_next_pal = CASE WHEN ? = 'finished' THEN 0 ELSE is_next_pal END,
			pal_order = CASE WHEN ? = 'finished' THEN NULL ELSE pal_order END,
			finished_at = CASE WHEN reading_status = 'in_progress' AND ? = 'finished' THEN ? ELSE finished_at END
		WHERE id = ?
		RETURNING id, openlibrary_edition_id, isbn, title, author, cover_url, is_next_pal, reading_status, genre_id, total_pages, pages_read, pal_order, created_at, started_at, finished_at
	`

	var book models.Book
	var genreID, totalPages, palOrder sql.NullInt64
	var startedAt, finishedAt sql.NullString
	err := s.db.QueryRowContext(ctx, query, status, status, status, status, time.Now().Format("2006-01-02"), id).Scan(
		&book.ID,
		&book.OpenLibraryEditionID,
		&book.ISBN,
		&book.Title,
		&book.Author,
		&book.CoverURL,
		&book.IsNextPal,
		&book.ReadingStatus,
		&genreID,
		&totalPages,
		&book.PagesRead,
		&palOrder,
		&book.CreatedAt,
		&startedAt,
		&finishedAt,
	)
	book.GenreID = nullableID(genreID)
	book.PalOrder = nullableInt(palOrder)
	book.TotalPages = nullableInt(totalPages)
	book.StartedAt = nullableDate(startedAt)
	book.FinishedAt = nullableDate(finishedAt)
	return book, err
}
func (s *Store) UpdateBookProgress(ctx context.Context, id int64, pagesRead int, totalPages *int) (models.Book, error) {
	if pagesRead < 0 || totalPages != nil && (*totalPages <= 0 || pagesRead > *totalPages) {
		return models.Book{}, ErrInvalidReadingProgress
	}

	var totalPagesValue any
	if totalPages != nil {
		totalPagesValue = *totalPages
	}

	const query = `
		UPDATE books
		SET pages_read = ?, total_pages = ?
		WHERE id = ?
		RETURNING id, openlibrary_edition_id, isbn, title, author, cover_url, is_next_pal, reading_status, genre_id, total_pages, pages_read, pal_order, created_at, started_at, finished_at
	`

	var book models.Book
	var genreID, storedTotalPages, palOrder sql.NullInt64
	var startedAt, finishedAt sql.NullString
	err := s.db.QueryRowContext(ctx, query, pagesRead, totalPagesValue, id).Scan(
		&book.ID,
		&book.OpenLibraryEditionID,
		&book.ISBN,
		&book.Title,
		&book.Author,
		&book.CoverURL,
		&book.IsNextPal,
		&book.ReadingStatus,
		&genreID,
		&storedTotalPages,
		&book.PagesRead,
		&palOrder,
		&book.CreatedAt,
		&startedAt,
		&finishedAt,
	)
	book.GenreID = nullableID(genreID)
	book.PalOrder = nullableInt(palOrder)
	book.TotalPages = nullableInt(storedTotalPages)
	book.StartedAt = nullableDate(startedAt)
	book.FinishedAt = nullableDate(finishedAt)
	return book, err
}

func (s *Store) ReorderNextPal(ctx context.Context, ids []int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `
		SELECT id
		FROM books
		WHERE is_next_pal = 1
		ORDER BY pal_order IS NULL, pal_order, id
	`)
	if err != nil {
		return err
	}

	current := make(map[int64]struct{})
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		current[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	if len(ids) != len(current) {
		return ErrInvalidPalOrder
	}

	seen := make(map[int64]struct{}, len(ids))
	for index, id := range ids {
		if _, exists := current[id]; !exists {
			return ErrInvalidPalOrder
		}
		if _, duplicate := seen[id]; duplicate {
			return ErrInvalidPalOrder
		}
		seen[id] = struct{}{}

		if _, err := tx.ExecContext(ctx, `UPDATE books SET pal_order = ? WHERE id = ? AND is_next_pal = 1`, index, id); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *Store) UpdateBookGenre(ctx context.Context, id int64, genreID *int64) error {
	var value any
	if genreID != nil {
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM genres WHERE id = ?`, *genreID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrGenreNotFound
		}
		value = *genreID
	}

	result, err := s.db.ExecContext(ctx, `UPDATE books SET genre_id = ? WHERE id = ?`, value, id)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) UpdateBookReadingDates(ctx context.Context, id int64, startedAt, finishedAt *time.Time) error {
	if startedAt != nil && finishedAt != nil && finishedAt.Before(*startedAt) {
		return ErrInvalidReadingDates
	}

	result, err := s.db.ExecContext(ctx, `
		UPDATE books
		SET started_at = ?, finished_at = ?
		WHERE id = ?
	`, dateValue(startedAt), dateValue(finishedAt), id)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) DeleteBook(ctx context.Context, id int64) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM books WHERE id = ?`, id)
	if err != nil {
		return err
	}

	deleted, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if deleted == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func scanBook(scanner interface{ Scan(...any) error }) (models.Book, error) {
	var book models.Book
	var genreID, totalPages, palOrder sql.NullInt64
	var genreName sql.NullString
	var startedAt, finishedAt sql.NullString
	err := scanner.Scan(
		&book.ID,
		&book.OpenLibraryEditionID,
		&book.ISBN,
		&book.Title,
		&book.Author,
		&book.CoverURL,
		&book.IsNextPal,
		&book.ReadingStatus,
		&genreID,
		&genreName,
		&totalPages,
		&book.PagesRead,
		&palOrder,
		&book.CreatedAt,
		&startedAt,
		&finishedAt,
	)
	book.GenreID = nullableID(genreID)
	book.PalOrder = nullableInt(palOrder)
	book.TotalPages = nullableInt(totalPages)
	book.StartedAt = nullableDate(startedAt)
	book.FinishedAt = nullableDate(finishedAt)
	if genreName.Valid {
		book.GenreName = genreName.String
	}
	return book, err
}

func nullableInt(value sql.NullInt64) *int {
	if !value.Valid {
		return nil
	}
	result := int(value.Int64)
	return &result
}

func nullableID(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	id := value.Int64
	return &id
}
func dateValue(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.Format("2006-01-02")
}

func nullableDate(value sql.NullString) *time.Time {
	if !value.Valid || len(value.String) < len("2006-01-02") {
		return nil
	}
	result, err := time.Parse("2006-01-02", value.String[:len("2006-01-02")])
	if err != nil {
		return nil
	}
	return &result
}
func (s *Store) ReadingStats(ctx context.Context, start, end *time.Time) (models.ReadingStats, error) {
	var stats models.ReadingStats
	startValue, endValue := "", ""
	if start != nil && end != nil {
		startValue = start.Format("2006-01-02")
		endValue = end.Format("2006-01-02")
	}

	err := s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN is_next_pal = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN reading_status = 'in_progress' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN reading_status = 'to_read' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN reading_status = 'to_buy' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN reading_status = 'finished' THEN 1 ELSE 0 END), 0)
		FROM books
	`).Scan(
		&stats.TotalBooks,
		&stats.PALBooks,
		&stats.InProgressBooks,
		&stats.ToReadBooks,
		&stats.ToBuyBooks,
		&stats.FinishedBooks,
	)
	if err != nil {
		return models.ReadingStats{}, err
	}

	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(pages_read), 0)
		FROM books
		WHERE reading_status = 'finished'
			AND (? = '' OR (
				finished_at IS NOT NULL
				AND finished_at >= ?
				AND finished_at < ?
			))
	`, startValue, startValue, endValue).Scan(&stats.PeriodFinishedBooks, &stats.PeriodPagesRead); err != nil {
		return models.ReadingStats{}, err
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT COALESCE(g.name, 'Aucun genre'), COUNT(b.id)
		FROM books b
		LEFT JOIN genres g ON g.id = b.genre_id
		GROUP BY g.id, g.name
		HAVING COUNT(b.id) > 0
		ORDER BY COUNT(b.id) DESC, COALESCE(g.name, 'Aucun genre') ASC
	`)
	if err != nil {
		return models.ReadingStats{}, err
	}
	defer rows.Close()

	stats.Genres = make([]models.GenreStat, 0)
	for rows.Next() {
		var genre models.GenreStat
		if err := rows.Scan(&genre.Name, &genre.Count); err != nil {
			return models.ReadingStats{}, err
		}
		if stats.TotalBooks > 0 {
			genre.Percent = genre.Count * 100 / stats.TotalBooks
		}
		stats.Genres = append(stats.Genres, genre)
	}
	if err := rows.Err(); err != nil {
		return models.ReadingStats{}, err
	}

	return stats, nil
}
