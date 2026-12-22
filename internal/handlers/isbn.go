package handlers

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

func (a *Application) recoverISBNs(w http.ResponseWriter, r *http.Request) {
	books, err := a.Store.BooksMissingISBN(r.Context())
	if err != nil {
		if r.Header.Get("HX-Request") == "true" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = fmt.Fprint(w, "Impossible de lire la bibliothèque.")
		} else {
			http.Redirect(w, r, "/library", http.StatusSeeOther)
		}
		return
	}

	recovered, skipped, failed := 0, 0, 0
	for _, book := range books {
		if r.Context().Err() != nil {
			return
		}
		id := strings.TrimSpace(book.OpenLibraryEditionID)
		var isbn string
		var lookupErr error
		switch {
		case strings.HasPrefix(id, "google:") && len(id) > len("google:") && a.GoogleBooks != nil:
			isbn, lookupErr = a.GoogleBooks.VolumeISBN(r.Context(), strings.TrimPrefix(id, "google:"))
		case strings.HasPrefix(id, "hardcover:") && a.Hardcover != nil:
			bookID, err := strconv.ParseInt(strings.TrimPrefix(id, "hardcover:"), 10, 64)
			if err == nil && bookID > 0 {
				isbn, lookupErr = a.Hardcover.BookISBN(r.Context(), bookID)
			}
		case strings.HasPrefix(id, "OL") && strings.HasSuffix(id, "M") && a.OpenLibrary != nil:
			if edition, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(id, "OL"), "M"), 10, 64); err == nil && edition > 0 {
				isbn, lookupErr = a.OpenLibrary.EditionISBN(r.Context(), id)
			}
		}
		if lookupErr != nil {
			failed++
			continue
		}
		if isbn == "" {
			skipped++
			continue
		}
		updated, err := a.Store.UpdateMissingISBN(r.Context(), book.ID, isbn)
		if err != nil {
			failed++
		} else if updated {
			recovered++
		} else {
			skipped++
		}
	}

	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, "/library", http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprintf(w, "ISBN récupérés : %d ; ignorés : %d ; échecs : %d. Certains anciens livres peuvent rester sans ISBN si leur source ne le fournit pas ou si l'ISBN existe déjà.", recovered, skipped, failed)
}
