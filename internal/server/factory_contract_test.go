package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRatesJSONRejectsZeroModel(t *testing.T) {
	const head = `{"prompt_byte_cap":400000,"max_tokens":8192,"models":`
	reject := []struct {
		name string
		raw  string
	}{
		{"lone", head + `[{"name":"m","input_cost_per_token":"0","output_cost_per_token":"0"}]}`},
		{"sibling", head + `[{"name":"m","input_cost_per_token":"0","output_cost_per_token":"0"},{"name":"f","input_cost_per_token":"0.000003","output_cost_per_token":"0.000015"}]}`},
		{"decimal", head + `[{"name":"m","input_cost_per_token":"0.0","output_cost_per_token":"0.000"}]}`},
		{"null", head + `[{"name":"m","input_cost_per_token":null,"output_cost_per_token":null}]}`},
		{"missing", head + `[{"name":"m"}]}`},
		{"negative", head + `[{"name":"m","input_cost_per_token":"-0.000001","output_cost_per_token":"0.000004"}]}`},
	}
	for _, tc := range reject {
		t.Run(tc.name, func(t *testing.T) {
			_, err := (factoryContract{Rates: json.RawMessage(tc.raw)}).ratesJSON()
			if err == nil {
				t.Fatal("zero or unpriced document was accepted")
			}
		})
	}
	raw := head + `[{"name":"m","input_cost_per_token":"0","output_cost_per_token":"0.000004"}]}`
	got, err := (factoryContract{Rates: json.RawMessage(raw)}).ratesJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, `"output_cost_per_token":"0.000004"`) {
		t.Fatalf("rates %s", got)
	}
}
