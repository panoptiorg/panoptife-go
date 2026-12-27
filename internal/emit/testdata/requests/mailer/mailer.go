// Package mailer is a service that gets messages from a topic.
package mailer

import (
	"context"
	"encoding/json"
	"log"

	"github.com/segmentio/kafka-go"
)

type Placed struct {
	Mail string `json:"mail"`
}

func Run(ctx context.Context) {
	read(ctx, kafka.NewReader(kafka.ReaderConfig{Topic: "orders.placed"}))
}

// read does not see the topic of its reader.
func read(ctx context.Context, reader *kafka.Reader) {
	for {
		m, err := reader.ReadMessage(ctx)
		if err != nil {
			return
		}
		var placed Placed
		json.Unmarshal(m.Value, &placed)
		log.Print(placed.Mail)
	}
}
