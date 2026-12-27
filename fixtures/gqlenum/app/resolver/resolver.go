// Package resolver implements the mutations; each one logs a part of its
// input.
package resolver

import (
	"context"
	"encoding/json"
	"log"

	"example.com/gqlenum/generated"
	"example.com/gqlenum/model"
)

type Resolver struct{}

func (r *Resolver) Mutation() generated.MutationResolver { return &mutationResolver{r} }

type mutationResolver struct{ *Resolver }

func (r *mutationResolver) Create(ctx context.Context, input model.Input) (string, error) {
	log.Printf("label %s", input.Label)
	for _, l := range input.Labels {
		log.Printf("labels %s", l)
	}
	log.Printf("loose %s, name %s", input.Loose, input.Name)
	buildLabels(input.Labels)
	occupationCode(input.Occupation)
	buildNotes(input.Notes)
	return "", nil
}

// Parse fills an input from a string argument with encoding/json: its
// labels come from the request text, not from the gqlgen decoder.
func (r *mutationResolver) Parse(ctx context.Context, raw string) (string, error) {
	var in model.Input
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "", err
	}
	log.Printf("parsed %s", in.Label)
	return "", nil
}

func (r *mutationResolver) Early(ctx context.Context, input model.EarlyInput) (string, error) {
	log.Printf("early %s", input.Label)
	return "", nil
}
