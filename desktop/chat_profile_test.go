package desktop

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestChatProfileReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.sqlite")
	const origin = "http://127.0.0.1:7090"
	for pass := 0; pass < 2; pass++ {
		db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if err = db.AutoMigrate(&desktopChatPreference{}); err != nil {
			t.Fatal(err)
		}
		bridge := &chatBridge{path: "/chat", db: db}
		h := bridge.wrap(origin, http.NotFoundHandler())
		check := func(method, body string, status int) dispatchProfile {
			t.Helper()
			r := httptest.NewRequest(method, origin+"/chat?action=profile", strings.NewReader(body))
			r.RemoteAddr = "127.0.0.1:1234"
			r.Header.Set("Origin", origin)
			r.Header.Set("X-Slate-Desktop", "chat")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != status {
				t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
			}
			var got dispatchProfile
			if status == 200 {
				if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
			}
			return got
		}
		if pass == 0 {
			if got := check("GET", "", 200); got != (dispatchProfile{}) {
				t.Fatalf("unexpected default %+v", got)
			}
			check("PUT", `{"host":"codex","model":"model-a"}`, 200)
			check("PUT", `{"host":"pi","model":" provider/model-b "}`, 200)
			check("PUT", `{"host":"codex","model":""}`, 400)
			check("PUT", `{"host":"unknown","model":"model-c"}`, 400)
		}
		if got := check("GET", "", 200); got != (dispatchProfile{Host: "pi", Model: "provider/model-b"}) {
			t.Fatalf("pass %d: %+v", pass, got)
		}
		sqlDB, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		if err = sqlDB.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
