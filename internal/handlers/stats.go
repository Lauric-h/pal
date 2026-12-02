package handlers

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"pal/internal/models"
)

type statsPageData struct {
	ActivePage    string
	Genres        []models.Genre
	GenreFilterID int64
	NextPalCount  int
	Stats         models.ReadingStats
	Period        string
	PeriodLabel   string
	Month         string
	Year          string
}

var frenchMonthNames = [...]string{
	"janvier", "février", "mars", "avril", "mai", "juin",
	"juillet", "août", "septembre", "octobre", "novembre", "décembre",
}

func statsRange(period, monthValue, yearValue string, now time.Time) (start, end *time.Time, label, month, year string, err error) {
	month = now.Format("2006-01")
	year = strconv.Itoa(now.Year())

	switch strings.TrimSpace(period) {
	case "", "all":
		return nil, nil, "Toutes les lectures", month, year, nil
	case "month":
		if strings.TrimSpace(monthValue) == "" {
			monthValue = month
		}
		parsed, parseErr := time.Parse("2006-01", monthValue)
		if parseErr != nil {
			return nil, nil, "", month, year, parseErr
		}
		first := time.Date(parsed.Year(), parsed.Month(), 1, 0, 0, 0, 0, time.UTC)
		last := first.AddDate(0, 1, 0)
		return &first, &last, fmt.Sprintf("%s %d", frenchMonthNames[parsed.Month()-1], parsed.Year()), monthValue, strconv.Itoa(parsed.Year()), nil
	case "year":
		if strings.TrimSpace(yearValue) == "" {
			yearValue = year
		}
		parsedYear, parseErr := strconv.Atoi(yearValue)
		if parseErr != nil || parsedYear < 1 || parsedYear > 9999 {
			return nil, nil, "", month, year, fmt.Errorf("année invalide")
		}
		first := time.Date(parsedYear, time.January, 1, 0, 0, 0, 0, time.UTC)
		last := first.AddDate(1, 0, 0)
		return &first, &last, strconv.Itoa(parsedYear), month, yearValue, nil
	default:
		return nil, nil, "", month, year, fmt.Errorf("période invalide")
	}
}

func (a *Application) stats(w http.ResponseWriter, r *http.Request) {
	period := strings.TrimSpace(r.URL.Query().Get("period"))
	if period == "" {
		period = "all"
	}
	month := strings.TrimSpace(r.URL.Query().Get("month"))
	year := strings.TrimSpace(r.URL.Query().Get("year"))
	start, end, label, month, year, err := statsRange(period, month, year, time.Now())
	if err != nil {
		http.Error(w, "période invalide", http.StatusBadRequest)
		return
	}

	stats, err := a.Store.ReadingStats(r.Context(), start, end)
	if err != nil {
		http.Error(w, "impossible de charger les statistiques", http.StatusInternalServerError)
		return
	}
	genres, err := a.Store.ListGenres(r.Context())
	if err != nil {
		http.Error(w, "impossible de charger les genres", http.StatusInternalServerError)
		return
	}

	a.render(w, http.StatusOK, "stats", statsPageData{
		ActivePage:   "stats",
		Genres:       genres,
		NextPalCount: stats.PALBooks,
		Stats:        stats,
		Period:       period,
		PeriodLabel:  label,
		Month:        month,
		Year:         year,
	})
}
