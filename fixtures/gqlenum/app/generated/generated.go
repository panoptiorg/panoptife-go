// Package generated has the shape of a gqlgen exec package: the resolver
// interfaces, the dispatchers, the argument functions and the unmarshalers.
package generated

import (
	"context"
	"fmt"

	"example.com/gqlenum/model"
	"github.com/99designs/gqlgen/graphql"
)

type ResolverRoot interface {
	Mutation() MutationResolver
}

type DirectiveRoot struct{}

type ComplexityRoot struct {
	Mutation struct{ Create, Parse, Early int }
}

type MutationResolver interface {
	Create(ctx context.Context, input model.Input) (string, error)
	Parse(ctx context.Context, raw string) (string, error)
	Early(ctx context.Context, input model.EarlyInput) (string, error)
}

type executionContext struct{ Resolvers ResolverRoot }

func (ec *executionContext) _Mutation_create(ctx context.Context, fc *graphql.FieldContext) (string, error) {
	return ec.Resolvers.Mutation().Create(ctx, fc.Args["input"].(model.Input))
}

func (ec *executionContext) _Mutation_parse(ctx context.Context, fc *graphql.FieldContext) (string, error) {
	return ec.Resolvers.Mutation().Parse(ctx, fc.Args["raw"].(string))
}

func (ec *executionContext) _Mutation_early(ctx context.Context, fc *graphql.FieldContext) (string, error) {
	return ec.Resolvers.Mutation().Early(ctx, fc.Args["input"].(model.EarlyInput))
}

func (ec *executionContext) field_Mutation_create_args(ctx context.Context, rawArgs map[string]any) (map[string]any, error) {
	var err error
	args := map[string]any{}
	arg0, err := graphql.ProcessArgField(ctx, rawArgs, "input", ec.unmarshalNInput2model)
	if err != nil {
		return nil, err
	}
	args["input"] = arg0
	return args, nil
}

func (ec *executionContext) field_Mutation_parse_args(ctx context.Context, rawArgs map[string]any) (map[string]any, error) {
	var err error
	args := map[string]any{}
	arg0, err := graphql.ProcessArgField(ctx, rawArgs, "raw", ec.unmarshalNString2string)
	if err != nil {
		return nil, err
	}
	args["raw"] = arg0
	return args, nil
}

func (ec *executionContext) field_Mutation_early_args(ctx context.Context, rawArgs map[string]any) (map[string]any, error) {
	var err error
	args := map[string]any{}
	arg0, err := graphql.ProcessArgField(ctx, rawArgs, "input", ec.unmarshalNEarlyInput2model)
	if err != nil {
		return nil, err
	}
	args["input"] = arg0
	return args, nil
}

func (ec *executionContext) unmarshalNString2string(ctx context.Context, v any) (string, error) {
	res, err := graphql.UnmarshalString(v)
	return res, graphql.ErrorOnPath(ctx, err)
}

func (ec *executionContext) unmarshalNInput2model(ctx context.Context, v any) (model.Input, error) {
	res, err := ec.unmarshalInputInput(ctx, v)
	return res, graphql.ErrorOnPath(ctx, err)
}

func (ec *executionContext) unmarshalNEarlyInput2model(ctx context.Context, v any) (model.EarlyInput, error) {
	res, err := ec.unmarshalInputEarlyInput(ctx, v)
	return res, graphql.ErrorOnPath(ctx, err)
}

func (ec *executionContext) unmarshalNLabel2model(ctx context.Context, v any) (model.Label, error) {
	var res model.Label
	err := res.UnmarshalGQL(v)
	return res, graphql.ErrorOnPath(ctx, err)
}

func (ec *executionContext) unmarshalOLabel2ptr(ctx context.Context, v any) (*model.Label, error) {
	if v == nil {
		return nil, nil
	}
	var res = new(model.Label)
	err := res.UnmarshalGQL(v)
	return res, graphql.ErrorOnPath(ctx, err)
}

func (ec *executionContext) unmarshalNOccupation2model(ctx context.Context, v any) (model.Occupation, error) {
	var res model.Occupation
	err := res.UnmarshalGQL(v)
	return res, graphql.ErrorOnPath(ctx, err)
}

func (ec *executionContext) unmarshalNPlain2model(ctx context.Context, v any) (model.Plain, error) {
	tmp, err := graphql.UnmarshalString(v)
	res := model.Plain(tmp)
	return res, graphql.ErrorOnPath(ctx, err)
}

func (ec *executionContext) unmarshalOPlain2slice(ctx context.Context, v any) ([]model.Plain, error) {
	if v == nil {
		return nil, nil
	}
	var vSlice []any
	vSlice = graphql.CoerceList(v)
	var err error
	res := make([]model.Plain, len(vSlice))
	for i := range vSlice {
		res[i], err = ec.unmarshalNPlain2model(ctx, vSlice[i])
		if err != nil {
			return nil, err
		}
	}
	return res, nil
}

func (ec *executionContext) unmarshalNLoose2model(ctx context.Context, v any) (model.Loose, error) {
	var res model.Loose
	err := res.UnmarshalGQL(v)
	return res, graphql.ErrorOnPath(ctx, err)
}

func (ec *executionContext) unmarshalOLabel2slice(ctx context.Context, v any) ([]model.Label, error) {
	if v == nil {
		return nil, nil
	}
	var vSlice []any
	vSlice = graphql.CoerceList(v)
	var err error
	res := make([]model.Label, len(vSlice))
	for i := range vSlice {
		res[i], err = ec.unmarshalNLabel2model(ctx, vSlice[i])
		if err != nil {
			return nil, err
		}
	}
	return res, nil
}

func (ec *executionContext) unmarshalInputInput(ctx context.Context, obj any) (model.Input, error) {
	var it model.Input
	asMap := map[string]any{}
	for k, v := range obj.(map[string]any) {
		asMap[k] = v
	}
	fieldsInOrder := [...]string{"name", "label", "labels", "opt", "loose", "occupation", "notes"}
	for _, k := range fieldsInOrder {
		v, ok := asMap[k]
		if !ok {
			continue
		}
		switch k {
		case "name":
			data, err := ec.unmarshalNString2string(ctx, v)
			if err != nil {
				return it, err
			}
			it.Name = data
		case "label":
			data, err := ec.unmarshalNLabel2model(ctx, v)
			if err != nil {
				return it, err
			}
			it.Label = data
		case "labels":
			data, err := ec.unmarshalOLabel2slice(ctx, v)
			if err != nil {
				return it, err
			}
			it.Labels = data
		case "opt":
			data, err := ec.unmarshalOLabel2ptr(ctx, v)
			if err != nil {
				return it, err
			}
			it.Opt = data
		case "loose":
			data, err := ec.unmarshalNLoose2model(ctx, v)
			if err != nil {
				return it, err
			}
			it.Loose = data
		case "occupation":
			data, err := ec.unmarshalNOccupation2model(ctx, v)
			if err != nil {
				return it, err
			}
			it.Occupation = data
		case "notes":
			data, err := ec.unmarshalOPlain2slice(ctx, v)
			if err != nil {
				return it, err
			}
			it.Notes = data
		}
	}
	return it, nil
}

// unmarshalInputEarlyInput stores the field before it tests the error.
func (ec *executionContext) unmarshalInputEarlyInput(ctx context.Context, obj any) (model.EarlyInput, error) {
	var it model.EarlyInput
	m, ok := obj.(map[string]any)
	if !ok {
		return it, fmt.Errorf("not an object")
	}
	if v, ok := m["label"]; ok {
		data, err := ec.unmarshalNLabel2model(ctx, v)
		it.Label = data
		if err != nil {
			return it, err
		}
	}
	return it, nil
}
