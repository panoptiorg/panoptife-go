// Package orders is a service that sends messages to a topic.
package orders

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/segmentio/kafka-go"
)

type Placed struct {
	Item string `json:"item"`
	Mail string `json:"mail"`
}

type queue interface {
	WriteMessages(ctx context.Context, messages ...kafka.Message) error
}

type server struct{ queue queue }

func Routes() {
	s := &server{queue: &kafka.Writer{Topic: "orders.placed"}}
	http.HandleFunc("POST /orders", s.create)
}

// create does not see the topic of its queue.
func (s *server) create(w http.ResponseWriter, r *http.Request) {
	value, _ := json.Marshal(Placed{Item: r.PathValue("item"), Mail: r.FormValue("mail")})
	s.queue.WriteMessages(r.Context(), kafka.Message{Key: []byte(r.FormValue("key")), Value: value})
}
