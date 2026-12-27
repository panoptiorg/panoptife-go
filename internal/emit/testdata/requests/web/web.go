// Package web is a service that calls the service notes.
package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
)

type NewNote struct {
	Text   string `json:"text"`
	Author string `json:"author"`
	Secret string `json:"-"`
	Rank   int
}

type Stored struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

func Routes() {
	http.HandleFunc("POST /save", Save)
	http.HandleFunc("GET /find", Find)
	http.HandleFunc("POST /post", Post)
}

// Save makes the request, and sends it with a client.
func Save(w http.ResponseWriter, r *http.Request) {
	body, _ := json.Marshal(NewNote{Text: r.FormValue("text"), Author: r.FormValue("author")})
	url := fmt.Sprintf("%s/users/%s/notes?kind=%s", os.Getenv("NOTES"), r.FormValue("user"), r.FormValue("kind"))
	req, err := http.NewRequest("POST", url, bytes.NewReader(body))
	if err != nil {
		return
	}
	resp, err := http.DefaultClient.Do(req.WithContext(r.Context()))
	if err != nil {
		return
	}
	var stored Stored
	json.NewDecoder(resp.Body).Decode(&stored)
	log.Print(stored.Text)
}

// Find sends a request without a body.
func Find(w http.ResponseWriter, r *http.Request) {
	http.Get("http://notes/users/" + r.FormValue("user"))
}

// Post writes the body into a buffer.
func Post(w http.ResponseWriter, r *http.Request) {
	var buffer bytes.Buffer
	json.NewEncoder(&buffer).Encode(&NewNote{Text: r.FormValue("text")})
	http.Post("http://notes/post", "application/json", &buffer)
}

// send gets all of the address from its caller: it has no contract.
func send(address string) { http.Get(address) }

func Send() { send(os.Getenv("ADDRESS")) }

// build makes a request that another function sends.
func build(user string) (*http.Request, error) {
	return http.NewRequest(http.MethodDelete, "http://notes/users/"+user, nil)
}

func Drop(w http.ResponseWriter, r *http.Request) {
	if req, err := build(r.FormValue("user")); err == nil {
		http.DefaultClient.Do(req)
	}
}

// client is a client of the program itself, with the method of http.Client.
type client struct{ http *http.Client }

func (c client) Do(req *http.Request) (*http.Response, error) { return c.http.Do(req) }

func Own(text string) {
	req, _ := http.NewRequest("POST", "http://notes/post", bytes.NewBufferString(text))
	client{http.DefaultClient}.Do(req)
}
