package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"pal/internal/models"

	_ "modernc.org/sqlite"
)

func TestBookProgressMigrationAndUpdate(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	_, err = db.ExecContext(ctx, `
		CREATE TABLE genres (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL UNIQUE
		);
		CREATE TABLE books (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			openlibrary_edition_id TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL,
			author TEXT NOT NULL,
			cover_url TEXT NOT NULL DEFAULT '',
			is_next_pal INTEGER NOT NULL DEFAULT 0,
			reading_status TEXT NOT NULL DEFAULT 'to_read',
			genre_id INTEGER REFERENCES genres(id) ON DELETE SET NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`)
	if err != nil {
		t.Fatal(err)
	}

	library := New(db)
	if err := library.Init(ctx); err != nil {
		t.Fatal(err)
	}

	created, err := library.CreateBook(ctx, models.Book{
		OpenLibraryEditionID: "OL1M",
		Title:                "Livre test",
	})
	if err != nil {
		t.Fatal(err)
	}
	startedAt := time.Date(2026, time.January, 3, 0, 0, 0, 0, time.UTC)
	finishedAt := time.Date(2026, time.January, 10, 0, 0, 0, 0, time.UTC)
	if err := library.UpdateBookReadingDates(ctx, created.ID, &startedAt, &finishedAt); err != nil {
		t.Fatal(err)
	}
	if err := library.UpdateBookReadingDates(ctx, created.ID, &finishedAt, &startedAt); !errors.Is(err, ErrInvalidReadingDates) {
		t.Fatalf("expected invalid reading dates, got %v", err)
	}

	totalPages := 300
	updated, err := library.UpdateBookProgress(ctx, created.ID, 42, &totalPages)
	if err != nil {
		t.Fatal(err)
	}
	if updated.PagesRead != 42 || updated.TotalPages == nil || updated.TotalPagesValue() != 300 {
		t.Fatalf("unexpected progress: %+v", updated)
	}

	if _, err := library.UpdateBookProgress(ctx, created.ID, 301, &totalPages); !errors.Is(err, ErrInvalidReadingProgress) {
		t.Fatalf("expected invalid progress, got %v", err)
	}

	books, err := library.ListBooks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 || books[0].PagesRead != 42 || books[0].TotalPagesValue() != 300 ||
		books[0].StartedAt == nil || !books[0].StartedAt.Equal(startedAt) ||
		books[0].FinishedAt == nil || !books[0].FinishedAt.Equal(finishedAt) {
		t.Fatalf("unexpected listed books: %+v", books)
	}
	working, err := library.CreateBook(ctx, models.Book{
		OpenLibraryEditionID: "OL2M",
		Title:                "Livre terminé",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := library.UpdateReadingStatus(ctx, working.ID, models.StatusInProgress); err != nil {
		t.Fatal(err)
	}
	finished, err := library.UpdateReadingStatus(ctx, working.ID, models.StatusFinished)
	if err != nil {
		t.Fatal(err)
	}
	if finished.FinishedAt == nil || finished.FinishedAt.Format("2006-01-02") != time.Now().Format("2006-01-02") {
		t.Fatalf("expected finish date today, got %+v", finished.FinishedAt)
	}
}

func TestSearchBooksByTitle(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	library := New(db)
	if err := library.Init(ctx); err != nil {
		t.Fatal(err)
	}

	_, err = library.CreateBook(ctx, models.Book{
		OpenLibraryEditionID: "OL1M",
		Title:                "Le Petit Prince",
		Author:               "Antoine de Saint-Exupéry",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = library.CreateBook(ctx, models.Book{
		OpenLibraryEditionID: "OL2M",
		Title:                "Germinal",
		Author:               "Émile Zola",
	})
	if err != nil {
		t.Fatal(err)
	}

	books, err := library.SearchBooksByTitle(ctx, "petit")
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 || books[0].Title != "Le Petit Prince" {
		t.Fatalf("unexpected title search results: %+v", books)
	}

	books, err = library.SearchBooksByTitle(ctx, "Zola")
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 0 {
		t.Fatalf("author matched title search: %+v", books)
	}
}

func TestReorderNextPal(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	library := New(db)
	if err := library.Init(ctx); err != nil {
		t.Fatal(err)
	}

	created := make([]models.Book, 3)
	for index := range created {
		created[index], err = library.CreateBook(ctx, models.Book{
			OpenLibraryEditionID: "order-" + string(rune('1'+index)),
			Title:                "Book " + string(rune('1'+index)),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := library.ToggleNextPal(ctx, created[index].ID); err != nil {
			t.Fatal(err)
		}
	}

	if err := library.ReorderNextPal(ctx, []int64{created[0].ID, created[2].ID, created[1].ID}); err != nil {
		t.Fatal(err)
	}

	books, err := library.ListBooks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	orders := make(map[int64]int)
	for _, book := range books {
		if book.PalOrder == nil {
			t.Fatalf("book %d has no PAL order", book.ID)
		}
		orders[book.ID] = *book.PalOrder
	}
	if orders[created[0].ID] != 0 || orders[created[2].ID] != 1 || orders[created[1].ID] != 2 {
		t.Fatalf("unexpected PAL order: %+v", orders)
	}
}

func TestReadingStats(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	library := New(db)
	if err := library.Init(ctx); err != nil {
		t.Fatal(err)
	}

	var romansID, devID int64
	if err := db.QueryRowContext(ctx, `SELECT id FROM genres WHERE name = 'Romans'`).Scan(&romansID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT id FROM genres WHERE name = 'Dev'`).Scan(&devID); err != nil {
		t.Fatal(err)
	}

	create := func(id, title string, pages int, genreID int64, status models.ReadingStatus, finished string) models.Book {
		book, err := library.CreateBook(ctx, models.Book{
			OpenLibraryEditionID: id,
			Title:                title,
			TotalPages:           &pages,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := library.UpdateBookGenre(ctx, book.ID, &genreID); err != nil {
			t.Fatal(err)
		}
		if _, err := library.UpdateBookProgress(ctx, book.ID, pages, &pages); err != nil {
			t.Fatal(err)
		}
		if status == models.StatusFinished {
			finishedAt, err := time.Parse("2006-01-02", finished)
			if err != nil {
				t.Fatal(err)
			}
			if err := library.UpdateBookReadingDates(ctx, book.ID, nil, &finishedAt); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := library.UpdateReadingStatus(ctx, book.ID, status); err != nil {
			t.Fatal(err)
		}
		return book
	}

	create("stats-1", "Janvier", 300, romansID, models.StatusFinished, "2026-01-10")
	create("stats-2", "Février", 200, devID, models.StatusFinished, "2026-02-10")
	palBook := create("stats-3", "En cours", 50, romansID, models.StatusInProgress, "")
	if _, err := library.ToggleNextPal(ctx, palBook.ID); err != nil {
		t.Fatal(err)
	}

	all, err := library.ReadingStats(ctx, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if all.TotalBooks != 3 || all.PALBooks != 1 || all.FinishedBooks != 2 ||
		all.PeriodFinishedBooks != 2 || all.PeriodPagesRead != 500 {
		t.Fatalf("unexpected all stats: %+v", all)
	}

	start := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC)
	january, err := library.ReadingStats(ctx, &start, &end)
	if err != nil {
		t.Fatal(err)
	}
	if january.PeriodFinishedBooks != 1 || january.PeriodPagesRead != 300 {
		t.Fatalf("unexpected January stats: %+v", january)
	}
	if len(all.Genres) != 2 || all.Genres[0].Name != "Romans" || all.Genres[0].Count != 2 {
		t.Fatalf("unexpected genre stats: %+v", all.Genres)
	}
}
