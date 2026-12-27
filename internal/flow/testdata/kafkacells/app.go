// Package kafkacells holds Kafka produce and consume shapes for the topic
// cells. Each consumer runs three statements in
// order — Exec(payload), Exec(topic), Exec(key) — so a test can tell which
// one the topic cell reaches.
package kafkacells

import (
	"context"
	"database/sql"
	"os"

	"github.com/IBM/sarama"
	"github.com/segmentio/kafka-go"
	"github.com/twmb/franz-go/pkg/kgo"
)

// the writer names the topic; the message comes from the caller
func Publish(ctx context.Context, msg kafka.Message) error {
	w := &kafka.Writer{Topic: "orders"}
	return w.WriteMessages(ctx, msg)
}

// kafka-go rejects both at runtime; the writer is decisive
func Both(ctx context.Context, b []byte) {
	w := &kafka.Writer{Topic: "wtopic"}
	w.WriteMessages(ctx, kafka.Message{Topic: "mtopic", Value: b})
}

// only the payload goes into the cell
func Write(ctx context.Context, key, val []byte) {
	w := &kafka.Writer{Topic: "orders"}
	w.WriteMessages(ctx, kafka.Message{Key: key, Value: val})
}

// only the payload comes out of it
func Read(ctx context.Context, db *sql.DB) {
	r := kafka.NewReader(kafka.ReaderConfig{Topic: "orders"})
	m, _ := r.ReadMessage(ctx)
	db.Exec(string(m.Value))
	db.Exec(m.Topic)
	db.Exec(string(m.Key))
}

type handler struct{ db *sql.DB }

func (handler) Setup(sarama.ConsumerGroupSession) error   { return nil }
func (handler) Cleanup(sarama.ConsumerGroupSession) error { return nil }

func (h handler) ConsumeClaim(_ sarama.ConsumerGroupSession, c sarama.ConsumerGroupClaim) error {
	for m := range c.Messages() {
		h.db.Exec(string(m.Value))
		h.db.Exec(m.Topic)
		h.db.Exec(string(m.Key))
	}
	return nil
}

func Run(ctx context.Context, g sarama.ConsumerGroup, db *sql.DB) error {
	return g.Consume(ctx, []string{"orders"}, handler{db})
}

// franz-go hands each record to a callback
func Each(ctx context.Context, db *sql.DB) {
	cl, _ := kgo.NewClient(kgo.ConsumeTopics("orders"))
	cl.PollFetches(ctx).EachRecord(func(r *kgo.Record) {
		db.Exec(string(r.Value))
		db.Exec(r.Topic)
		db.Exec(string(r.Key))
	})
}

// an environment symbol and a literal that looks like one
func Env(ctx context.Context, b []byte) {
	w := &kafka.Writer{Topic: os.Getenv("PFX") + "-orders"}
	w.WriteMessages(ctx, kafka.Message{Value: b})
}

func Lit(ctx context.Context, b []byte) {
	w := &kafka.Writer{Topic: "env:PFX-orders"}
	w.WriteMessages(ctx, kafka.Message{Value: b})
}

// recHandler.handle is given as the callback in two places, for two topics:
// each method value makes its own bound wrapper.
type recHandler struct{ db *sql.DB }

func (h recHandler) handle(r *kgo.Record) { h.db.Exec(string(r.Value)) }

func EachTwice(ctx context.Context, h recHandler) {
	a, _ := kgo.NewClient(kgo.ConsumeTopics("alpha"))
	a.PollFetches(ctx).EachRecord(h.handle)
	b, _ := kgo.NewClient(kgo.ConsumeTopics("beta"))
	b.PollFetches(ctx).EachRecord(h.handle)
}
