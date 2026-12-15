package handlers

import (
	"net/http"
	"strings"

	"btcpp-web/internal/config"
	"btcpp-web/internal/helpers"
)

type transcriptSearchPage struct {
	Query string
	Year  uint
}

func RecordingSearch(w http.ResponseWriter, r *http.Request, app *config.AppContext) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if len([]rune(query)) > 200 || strings.ContainsRune(query, 0) {
		http.Error(w, "Invalid search", 400)
		return
	}
	page := transcriptSearchPage{Query: query, Year: helpers.CurrentYear()}
	if err := app.TemplateCache.ExecuteTemplate(w, "recording_search.tmpl", page); err != nil {
		app.Err.Printf("transcript search template: %v", err)
	}
}
