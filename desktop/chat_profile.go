package desktop

import (
	"encoding/json"
	"net/http"
	"strings"

	"gorm.io/gorm/clause"
)

// One complete selection per desktop database. Never share the dispatch
// profiles of individual engineers or expose this setting through REST.
type desktopChatPreference struct {
	ID      int
	Profile dispatchProfile `gorm:"embedded"`
}

func (b *chatBridge) chatProfile(w http.ResponseWriter, r *http.Request) {
	if b.db == nil {
		http.Error(w, "Chat preferences unavailable", http.StatusServiceUnavailable)
		return
	}
	db := b.db.WithContext(r.Context())
	row := desktopChatPreference{ID: 1}
	switch r.Method {
	case http.MethodGet:
		if err := db.Find(&row).Error; err != nil {
			http.Error(w, "Could not read chat preferences", http.StatusInternalServerError)
			return
		}
	case http.MethodPut:
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&row.Profile); err != nil {
			http.Error(w, "Invalid chat preferences", http.StatusBadRequest)
			return
		}
		row.Profile.Model = strings.TrimSpace(row.Profile.Model)
		if row.Profile.Model == "" || !row.Profile.valid(r.Context()) {
			http.Error(w, "Invalid chat model", http.StatusBadRequest)
			return
		}
		if err := db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error; err != nil {
			http.Error(w, "Could not save chat preferences", http.StatusInternalServerError)
			return
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writeDispatchJSON(w, row.Profile)
}
