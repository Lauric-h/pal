package handlers

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"pal/internal/models"
	"pal/internal/store"

	"golang.org/x/text/unicode/norm"
)

type pageData struct {
	ActivePage      string
	Genres          []models.Genre
	GenreFilterID   int64
	GenreFilterName string
	StatusFilter    models.ReadingStatus
	NextPal         []bookCardData
	CurrentPal      *bookCardData
	PalQueue        []bookCardData
	NextPalCount    int
	Books           []bookCardData
	Sections        []bookSection
	TitleGroups     []titleGroup
	StatusCounts    []statusCount
	TotalCount      int
	Search          searchData
	SearchQuery     string
	SearchProvider  string
}

type bookSection struct {
	Label string
	Class string
	Books []bookCardData
}

type titleGroup struct {
	Letter string
	Books  []bookCardData
}

type statusCount struct {
	Status models.ReadingStatus
	Label  string
	Class  string
	Count  int
}

type bookCardData struct {
	Book            models.Book
	Genres          []models.Genre
	SelectedGenreID int64
	ProgressLabel   string
	PalPosition     int
}

var bookSectionDefinitions = []struct {
	status models.ReadingStatus
	label  string
	class  string
}{
	{models.StatusInProgress, "EN COURS", "in-progress"},
	{models.StatusToRead, "À LIRE", "to-read"},
	{models.StatusToBuy, "À ACHETER", "to-buy"},
	{models.StatusFinished, "TERMINÉ", "finished"},
}

func makePageData(books []models.Book, genres []models.Genre) pageData {
	data := pageData{Genres: genres}

	for _, book := range books {
		card := makeBookCard(book, genres)
		data.Books = append(data.Books, card)

		if book.IsNextPal {
			data.NextPal = append(data.NextPal, card)
		}
	}

	sort.SliceStable(data.NextPal, func(i, j int) bool {
		left, right := data.NextPal[i].Book, data.NextPal[j].Book
		if left.PalOrder != nil && right.PalOrder != nil && *left.PalOrder != *right.PalOrder {
			return *left.PalOrder < *right.PalOrder
		}
		if left.PalOrder != nil && right.PalOrder == nil {
			return true
		}
		if left.PalOrder == nil && right.PalOrder != nil {
			return false
		}
		if !left.CreatedAt.Equal(right.CreatedAt) {
			return left.CreatedAt.Before(right.CreatedAt)
		}
		return left.ID < right.ID
	})

	if len(data.NextPal) > 0 && data.NextPal[0].Book.ReadingStatus == models.StatusInProgress {
		data.CurrentPal = &data.NextPal[0]
		data.PalQueue = append(data.PalQueue, data.NextPal[1:]...)
	} else {
		data.PalQueue = append(data.PalQueue, data.NextPal...)
	}
	data.NextPalCount = len(data.PalQueue)

	for index := range data.PalQueue {
		data.PalQueue[index].PalPosition = index + 1
	}

	data.Sections = makeBookSections(data.Books)

	return data
}

func makeBookSections(books []bookCardData) []bookSection {
	sections := make([]bookSection, 0, len(bookSectionDefinitions))

	for _, definition := range bookSectionDefinitions {
		section := bookSection{
			Label: definition.label,
			Class: definition.class,
		}

		for _, book := range books {
			if book.Book.ReadingStatus == definition.status {
				section.Books = append(section.Books, book)
			}
		}

		if len(section.Books) > 0 {
			sections = append(sections, section)
		}
	}

	return sections
}

// makeTitleGroups sorts books alphabetically by title, ignoring accents,
// then groups them by the first letter.
func makeTitleGroups(books []bookCardData) []titleGroup {
	sortedBooks := append([]bookCardData(nil), books...)

	sort.SliceStable(sortedBooks, func(i, j int) bool {
		return titleSortKey(sortedBooks[i].Book.Title) < titleSortKey(sortedBooks[j].Book.Title)
	})

	groups := make([]titleGroup, 0)

	for _, book := range sortedBooks {
		letter := firstLetter(book.Book.Title)

		if len(groups) == 0 || groups[len(groups)-1].Letter != letter {
			groups = append(groups, titleGroup{Letter: letter})
		}

		last := &groups[len(groups)-1]
		last.Books = append(last.Books, book)
	}

	return groups
}

// titleSortKey returns a normalized version of a title for sorting.
// Accents and other diacritical marks are ignored.
func titleSortKey(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}

	normalized := norm.NFD.String(strings.ToLower(title))

	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}

		return r
	}, normalized)
}

func firstLetter(title string) string {
	key := titleSortKey(title)

	if key == "" {
		return "#"
	}

	return strings.ToUpper(string([]rune(key)[0]))
}

// makeStatusCounts returns the count of books per reading status, used for
// the filter pills on the library page. Always returns all four statuses,
// even when their count is zero.
func makeStatusCounts(books []bookCardData) []statusCount {
	counts := make([]statusCount, 0, len(bookSectionDefinitions))

	for _, definition := range bookSectionDefinitions {
		count := 0

		for _, book := range books {
			if book.Book.ReadingStatus == definition.status {
				count++
			}
		}

		counts = append(counts, statusCount{
			Status: definition.status,
			Label:  definition.label,
			Class:  definition.class,
			Count:  count,
		})
	}

	return counts
}

func makeBookCard(book models.Book, genres []models.Genre) bookCardData {
	selectedGenreID := int64(0)

	if book.GenreID != nil {
		selectedGenreID = *book.GenreID
	}

	return bookCardData{
		Book:            book,
		Genres:          genres,
		SelectedGenreID: selectedGenreID,
		ProgressLabel:   progressLabel(book),
	}
}

func progressLabel(book models.Book) string {
	if book.TotalPages == nil {
		return fmt.Sprintf("%d pages lues", book.PagesRead)
	}
	return fmt.Sprintf("%d/%d pages — %d %%", book.PagesRead, book.TotalPagesValue(), progressPercent(book))
}

func progressPercent(book models.Book) int {
	if book.TotalPages == nil || book.TotalPagesValue() <= 0 {
		return 0
	}
	return book.PagesRead * 100 / book.TotalPagesValue()
}

func (a *Application) home(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/search", http.StatusSeeOther)
}

func (a *Application) pageData(ctx context.Context) (pageData, error) {
	books, err := a.Store.ListBooks(ctx)
	if err != nil {
		return pageData{}, err
	}

	genres, err := a.Store.ListGenres(ctx)
	if err != nil {
		return pageData{}, err
	}

	return makePageData(books, genres), nil
}

func (a *Application) library(w http.ResponseWriter, r *http.Request) {
	genreID, err := optionalID(r.URL.Query().Get("genre"))
	if err != nil {
		http.Error(w, "genre invalide", http.StatusBadRequest)
		return
	}

	status := models.ReadingStatus(strings.TrimSpace(r.URL.Query().Get("status")))
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if status != "" && !models.IsValidReadingStatus(status) {
		http.Error(w, "statut invalide", http.StatusBadRequest)
		return
	}

	genres, err := a.Store.ListGenres(r.Context())
	if err != nil {
		http.Error(w, "impossible de charger les genres", http.StatusInternalServerError)
		return
	}

	// Books within the current genre scope, ignoring status — used to
	// compute the "Tous" total and the per-status pill counts.
	scopedBooks, err := a.Store.ListBooksFiltered(r.Context(), genreID, "")
	if err != nil {
		http.Error(w, "impossible de charger les livres", http.StatusInternalServerError)
		return
	}

	scopedCards := make([]bookCardData, 0, len(scopedBooks))

	for _, book := range scopedBooks {
		scopedCards = append(scopedCards, makeBookCard(book, genres))
	}

	// Books actually displayed below the toolbar (status and search applied too).
	displayedBooks := scopedBooks

	if status != "" || query != "" {
		displayedBooks, err = a.Store.SearchBooksFiltered(r.Context(), genreID, status, query)
		if err != nil {
			http.Error(w, "impossible de charger les livres", http.StatusInternalServerError)
			return
		}
	}

	data := pageData{
		Genres:       genres,
		ActivePage:   "library",
		StatusFilter: status,
		SearchQuery:  query,
	}

	for _, book := range displayedBooks {
		data.Books = append(data.Books, makeBookCard(book, genres))
	}

	data.TitleGroups = makeTitleGroups(data.Books)
	data.StatusCounts = makeStatusCounts(scopedCards)
	data.TotalCount = len(scopedCards)

	if genreID != nil {
		data.GenreFilterID = *genreID

		for _, genre := range genres {
			if genre.ID == *genreID {
				data.GenreFilterName = genre.Name
				break
			}
		}
	}

	a.render(w, http.StatusOK, "library", data)
}

func (a *Application) pal(w http.ResponseWriter, r *http.Request) {
	data, err := a.pageData(r.Context())
	if err != nil {
		http.Error(w, "impossible de charger les livres", http.StatusInternalServerError)
		return
	}

	data.ActivePage = "pal"

	a.render(w, http.StatusOK, "pal", data)
}

func (a *Application) reorderPal(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "ordre invalide", http.StatusBadRequest)
		return
	}

	rawIDs := strings.Split(strings.TrimSpace(r.FormValue("order")), ",")
	if len(rawIDs) == 1 && rawIDs[0] == "" {
		http.Error(w, "ordre invalide", http.StatusBadRequest)
		return
	}

	ids := make([]int64, 0, len(rawIDs))
	for _, rawID := range rawIDs {
		id, err := strconv.ParseInt(strings.TrimSpace(rawID), 10, 64)
		if err != nil || id < 1 {
			http.Error(w, "ordre invalide", http.StatusBadRequest)
			return
		}
		ids = append(ids, id)
	}

	if err := a.Store.ReorderNextPal(r.Context(), ids); errors.Is(err, store.ErrInvalidPalOrder) {
		http.Error(w, "ordre invalide", http.StatusBadRequest)
		return
	} else if err != nil {
		http.Error(w, "impossible de modifier l'ordre", http.StatusInternalServerError)
		return
	}

	w.Header().Set("HX-Refresh", "true")
	w.WriteHeader(http.StatusNoContent)
}

func (a *Application) createBook(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "requête invalide", http.StatusBadRequest)
		return
	}

	totalPages, err := optionalPositiveInt(strings.TrimSpace(r.FormValue("total_pages")))
	if err != nil {
		http.Error(w, "nombre total de pages invalide", http.StatusBadRequest)
		return
	}

	book := models.Book{
		OpenLibraryEditionID: strings.TrimSpace(r.FormValue("openlibrary_edition_id")),
		ISBN:                 models.NormalizeISBN(r.FormValue("isbn")),
		Title:                formatInput(r.FormValue("title")),
		Author:               formatInput(r.FormValue("author")),
		CoverURL:             strings.TrimSpace(r.FormValue("cover_url")),
		TotalPages:           totalPages,
	}

	if book.OpenLibraryEditionID == "" || book.Title == "" {
		http.Error(w, "identifiant et titre requis", http.StatusBadRequest)
		return
	}

	if !strings.HasPrefix(book.OpenLibraryEditionID, "google:") &&
		!strings.HasPrefix(book.OpenLibraryEditionID, "hardcover:") &&
		a.OpenLibrary != nil {
		if pages, lookupErr := a.OpenLibrary.EditionPages(r.Context(), book.OpenLibraryEditionID); lookupErr == nil && pages != nil {
			book.TotalPages = pages
		}
	}

	created, err := a.Store.CreateBook(r.Context(), book)
	if errors.Is(err, store.ErrBookExists) {
		a.render(w, http.StatusConflict, "error", "livre déjà présent")
		return
	}

	if err != nil {
		http.Error(w, "impossible d'ajouter le livre", http.StatusInternalServerError)
		return
	}

	if strings.TrimSpace(r.FormValue("add_to")) == "pal" {
		created, err = a.Store.ToggleNextPal(r.Context(), created.ID)
		if err != nil {
			http.Error(w, "livre ajouté, mais impossible de le mettre dans la PAL", http.StatusInternalServerError)
			return
		}
	}

	genres, err := a.Store.ListGenres(r.Context())
	if err != nil {
		http.Error(w, "impossible de charger les genres", http.StatusInternalServerError)
		return
	}

	a.render(w, http.StatusOK, "book-card", makeBookCard(created, genres))
}

func (a *Application) togglePal(w http.ResponseWriter, r *http.Request) {
	id, err := bookID(r)
	if err != nil {
		http.Error(w, "identifiant invalide", http.StatusBadRequest)
		return
	}

	book, err := a.Store.ToggleNextPal(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "livre introuvable", http.StatusNotFound)
		return
	}

	if err != nil {
		http.Error(w, "impossible de modifier le livre", http.StatusInternalServerError)
		return
	}

	a.render(w, http.StatusOK, "next-pal-button", book)
}

func (a *Application) updateStatus(w http.ResponseWriter, r *http.Request) {
	id, err := bookID(r)
	if err != nil {
		http.Error(w, "identifiant invalide", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "requête invalide", http.StatusBadRequest)
		return
	}

	status := models.ReadingStatus(strings.TrimSpace(r.FormValue("status")))

	_, err = a.Store.UpdateReadingStatus(r.Context(), id, status)
	if errors.Is(err, store.ErrInvalidReadingStatus) {
		http.Error(w, "statut invalide", http.StatusBadRequest)
		return
	}

	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "livre introuvable", http.StatusNotFound)
		return
	}

	if err != nil {
		http.Error(w, "impossible de modifier le statut", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (a *Application) updateGenre(w http.ResponseWriter, r *http.Request) {
	id, err := bookID(r)
	if err != nil {
		http.Error(w, "identifiant invalide", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "requête invalide", http.StatusBadRequest)
		return
	}

	genreID, err := optionalID(strings.TrimSpace(r.FormValue("genre_id")))
	if err != nil {
		http.Error(w, "genre invalide", http.StatusBadRequest)
		return
	}

	if err := a.Store.UpdateBookGenre(r.Context(), id, genreID); errors.Is(err, store.ErrGenreNotFound) {
		http.Error(w, "genre introuvable", http.StatusBadRequest)
		return
	} else if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "livre introuvable", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, "impossible de modifier le genre", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (a *Application) updateProgress(w http.ResponseWriter, r *http.Request) {
	id, err := bookID(r)
	if err != nil {
		http.Error(w, "identifiant invalide", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "requête invalide", http.StatusBadRequest)
		return
	}

	pagesRead, err := nonNegativeInt(strings.TrimSpace(r.FormValue("pages_read")))
	if err != nil {
		http.Error(w, "pages lues invalides", http.StatusBadRequest)
		return
	}
	totalPages, err := optionalPositiveInt(strings.TrimSpace(r.FormValue("total_pages")))
	if err != nil {
		http.Error(w, "nombre total de pages invalide", http.StatusBadRequest)
		return
	}

	_, err = a.Store.UpdateBookProgress(r.Context(), id, pagesRead, totalPages)
	if errors.Is(err, store.ErrInvalidReadingProgress) {
		http.Error(w, "progression invalide", http.StatusBadRequest)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "livre introuvable", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "impossible de modifier la progression", http.StatusInternalServerError)
		return
	}

	w.Header().Set("HX-Refresh", "true")
	w.WriteHeader(http.StatusOK)
}

func (a *Application) updateReadingDates(w http.ResponseWriter, r *http.Request) {
	id, err := bookID(r)
	if err != nil {
		http.Error(w, "identifiant invalide", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "requête invalide", http.StatusBadRequest)
		return
	}

	startedAt, err := optionalDate(strings.TrimSpace(r.FormValue("started_at")))
	if err != nil {
		http.Error(w, "date de début invalide", http.StatusBadRequest)
		return
	}
	finishedAt, err := optionalDate(strings.TrimSpace(r.FormValue("finished_at")))
	if err != nil {
		http.Error(w, "date de fin invalide", http.StatusBadRequest)
		return
	}
	if startedAt != nil && finishedAt != nil && finishedAt.Before(*startedAt) {
		http.Error(w, "dates de lecture invalides", http.StatusBadRequest)
		return
	}

	err = a.Store.UpdateBookReadingDates(r.Context(), id, startedAt, finishedAt)
	if errors.Is(err, store.ErrInvalidReadingDates) {
		http.Error(w, "dates de lecture invalides", http.StatusBadRequest)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "livre introuvable", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "impossible de modifier les dates de lecture", http.StatusInternalServerError)
		return
	}

	w.Header().Set("HX-Refresh", "true")
	w.WriteHeader(http.StatusNoContent)
}

func (a *Application) deleteBook(w http.ResponseWriter, r *http.Request) {
	id, err := bookID(r)
	if err != nil {
		http.Error(w, "identifiant invalide", http.StatusBadRequest)
		return
	}

	if err := a.Store.DeleteBook(r.Context(), id); errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "livre introuvable", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, "impossible de supprimer le livre", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func bookID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		return 0, errors.New("invalid book id")
	}

	return id, nil
}

func optionalID(value string) (*int64, error) {
	if value == "" {
		return nil, nil
	}

	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id < 1 {
		return nil, errors.New("invalid id")
	}

	return &id, nil
}

func nonNegativeInt(value string) (int, error) {
	if value == "" {
		return 0, errors.New("empty integer")
	}
	result, err := strconv.Atoi(value)
	if err != nil || result < 0 {
		return 0, errors.New("invalid non-negative integer")
	}
	return result, nil
}
func optionalPositiveInt(value string) (*int, error) {
	if value == "" {
		return nil, nil
	}
	result, err := strconv.Atoi(value)
	if err != nil || result <= 0 {
		return nil, errors.New("invalid positive integer")
	}
	return &result, nil
}

func optionalDate(value string) (*time.Time, error) {
	if value == "" {
		return nil, nil
	}
	result, err := time.Parse("2006-01-02", value)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func formatInput(input string) string {
	return strings.Trim(strings.TrimSpace(input), "\"")
}

func (a *Application) exportLibraryCSV(w http.ResponseWriter, r *http.Request) {
	genreID, err := optionalID(r.URL.Query().Get("genre"))
	if err != nil {
		http.Error(w, "genre invalide", http.StatusBadRequest)
		return
	}

	status := models.ReadingStatus(strings.TrimSpace(r.URL.Query().Get("status")))
	if status != "" && !models.IsValidReadingStatus(status) {
		http.Error(w, "statut invalide", http.StatusBadRequest)
		return
	}

	books, err := a.Store.ListBooksFiltered(r.Context(), genreID, status)
	if err != nil {
		http.Error(w, "impossible de charger les livres", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pal-library.csv"`)

	writer := csv.NewWriter(w)
	if err := writer.Write([]string{"auteur", "titre", "statut", "genre"}); err != nil {
		return
	}
	for _, book := range books {
		genre := book.GenreName
		if genre == "" {
			genre = "Aucun genre"
		}
		if err := writer.Write([]string{
			book.Author,
			book.Title,
			readingStatusLabel(book.ReadingStatus),
			genre,
		}); err != nil {
			return
		}
	}
	writer.Flush()
}

func readingStatusLabel(status models.ReadingStatus) string {
	switch status {
	case models.StatusInProgress:
		return "En cours"
	case models.StatusToRead:
		return "À lire"
	case models.StatusToBuy:
		return "À acheter"
	case models.StatusFinished:
		return "Terminé"
	default:
		return string(status)
	}
}
