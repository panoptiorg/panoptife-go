// Package notes is a service that keeps notes.
package notes

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
)

type Note struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

func Routes() {
	http.HandleFunc("POST /users/{id}/notes", Create)
	http.HandleFunc("POST /post", Raw)
}

func Create(w http.ResponseWriter, r *http.Request) {
	var in Note
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return
	}
	log.Print(in.Text)
	json.NewEncoder(w).Encode(Note{ID: r.PathValue("id"), Text: in.Text})
}

func Raw(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	log.Print(string(body))
}
