package models

import (
	"strings"
	"time"
	"unicode"
)

type Genre struct {
	ID    int64
	Name  string
	Count int
}

var DefaultGenres = []string{
	"Histoire",
	"Capital",
	"Antifascisme",
	"Anarchisme",
	"Marxisme",
	"Jeunesse",
	"Magazine",
	"Parentalité",
	"Dev",
	"Sport",
	"Mangas",
	"Classiques",
	"Romans",
	"Science-Fiction",
	"Polar",
	"Fantasy",
	"Colonisation",
	"Internationale",
}

type ReadingStatus string

const (
	StatusInProgress ReadingStatus = "in_progress"
	StatusToRead     ReadingStatus = "to_read"
	StatusToBuy      ReadingStatus = "to_buy"
	StatusFinished   ReadingStatus = "finished"
)

func IsValidReadingStatus(status ReadingStatus) bool {
	switch status {
	case StatusInProgress, StatusToRead, StatusToBuy, StatusFinished:
		return true
	default:
		return false
	}
}

type Book struct {
	ID                   int64
	OpenLibraryEditionID string
	ISBN                 string
	GenreID              *int64
	GenreName            string
	ReadingStatus        ReadingStatus
	Title                string
	Author               string
	CoverURL             string
	TotalPages           *int
	PagesRead            int
	IsNextPal            bool
	PalOrder             *int
	StartedAt            *time.Time
	FinishedAt           *time.Time
	CreatedAt            time.Time
}

// NormalizeISBN returns a valid ISBN-13, or an empty string for invalid input.
func NormalizeISBN(value string) string {
	value = strings.ToUpper(strings.Map(func(r rune) rune {
		if r == '-' || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, value))
	if len(value) == 10 {
		sum := 0
		for i := range 10 {
			digit := int(value[i] - '0')
			if i == 9 && value[i] == 'X' {
				digit = 10
			} else if digit < 0 || digit > 9 {
				return ""
			}
			sum += (10 - i) * digit
		}
		if sum%11 != 0 {
			return ""
		}
		value = "978" + value[:9]
	} else if len(value) != 13 || (!strings.HasPrefix(value, "978") && !strings.HasPrefix(value, "979")) {
		return ""
	}
	sum := 0
	for i := range 12 {
		digit := int(value[i] - '0')
		if digit < 0 || digit > 9 {
			return ""
		}
		if i%2 == 1 {
			digit *= 3
		}
		sum += digit
	}
	check := byte('0' + (10-sum%10)%10)
	if len(value) == 13 && value[12] != check {
		return ""
	}
	return value[:12] + string(check)
}

// FirstISBN returns the first valid canonical ISBN in values.
func FirstISBN(values []string) string {
	for _, value := range values {
		if isbn := NormalizeISBN(value); isbn != "" {
			return isbn
		}
	}
	return ""
}

func (book Book) TotalPagesValue() int {
	if book.TotalPages == nil {
		return 0
	}
	return *book.TotalPages
}
func (book Book) StartedDateValue() string {
	if book.StartedAt == nil {
		return ""
	}
	return book.StartedAt.Format("2006-01-02")
}

func (book Book) FinishedDateValue() string {
	if book.FinishedAt == nil {
		return ""
	}
	return book.FinishedAt.Format("2006-01-02")
}
