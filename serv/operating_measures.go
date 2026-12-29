package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// The private job carries just the revision. Resolve field names at the point
// of use, under the current source permissions.
func (s *graphjinService) measures(ctx context.Context) ([]measureBinding, error) {
	version := int64(-1)
	if c, _ := ctx.Value(operatingKey{}).(*gjagent.OperatingContext); c != nil {
		version = c.Revisions["installation"]
	}
	l, err := s.operatingLayer(ctx, "installation", version)
	return l.Measures, err
}
func (s *graphjinService) measureContext(ctx context.Context, scalar bool) (context.Context, error) {
	measures, err := s.measures(ctx)
	if err != nil {
		return ctx, err
	}
	var dims []core.MeasureDimension
	for _, m := range measures {
		if m.CurrencyColumn != "" {
			dims = append(dims, core.MeasureDimension{Database: m.Database, Schema: m.Schema, Table: m.Table, Column: m.Column, Dimension: m.CurrencyColumn})
		}
	}
	return core.WithMeasureDimensions(ctx, dims, scalar), nil
}

func (s *graphjinService) measureDetails(ctx context.Context, result agentCatalogResult) (agentCatalogResult, error) {
	measures, err := s.measures(ctx)
	if err != nil {
		return agentCatalogResult{}, err
	}
	for _, card := range result.Cards {
		if card.Kind != "table" && card.Kind != "column" {
			continue
		}
		for _, m := range measures {
			if card.DatabaseName != m.Database || card.SchemaName != m.Schema || card.TableName != m.Table || card.ColumnName != "" && card.ColumnName != m.Column || !s.visibleMeasure(ctx, m) {
				continue
			}
			raw, _ := json.Marshal(m)
			result.Details = append(result.Details, core.CatalogCardDetail{ID: card.ID + ":measure:" + m.Column, CardID: card.ID, Section: "measure", DataJSON: string(raw), Content: "Stored units per major unit are 10^scale. Use the currency field for grouping when present."})
		}
	}
	return result, nil
}

func (s *graphjinService) metricMeasure(ctx context.Context, d metricDefinition, cols map[string]core.ColumnInfo) (measureBinding, error) {
	var m measureBinding
	if d.Operation != "sum" {
		return m, nil
	}
	if strings.HasSuffix(d.Column, "_cents") {
		m.Unit, m.Scale = "cents", 2
		m.CurrencyColumn = core.MoneyDimension(d.Column, func(name string) bool { return cols[name].Name != "" })
	}
	measures, err := s.measures(ctx)
	if err != nil {
		return m, err
	}
	for _, b := range measures {
		if d.Database != b.Database || d.Schema != b.Schema || d.Table != b.Table || d.Column != b.Column {
			continue
		}
		if !s.visibleMeasure(ctx, b) || m.CurrencyColumn != "" && b.CurrencyColumn != m.CurrencyColumn {
			return m, errMetricUnavailable
		}
		m = b
	}
	if m.CurrencyColumn != "" && !metricIdentifier.MatchString(m.CurrencyColumn) {
		return m, errMetricUnavailable
	}
	return m, nil
}

// Grouped sums prove a single currency in the same read. A one-row page
// cannot establish this, so grouped metric queries explicitly request two.
func metricCurrency(data map[string]json.RawMessage, field string) (string, error) {
	if field == "" {
		return "", nil
	}
	var code string
	if json.Unmarshal(data[field], &code) != nil || !validCurrency(code) {
		return "", errors.New("the payment currency could not be verified")
	}
	return code, nil
}

func (d metricDefinition) display(value, observed string) string {
	code := d.Measure.Currency
	if observed != "" {
		code = observed
	}
	if code == "" {
		if d.Unit == "" || d.Unit == "number" {
			return value
		}
		return value + " " + d.Unit
	}
	scale := d.Measure.Scale
	n, ok := new(big.Rat).SetString(value)
	if !ok || scale < 0 || scale > 9 {
		return value + " " + d.Unit
	}
	divisor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)
	n.Quo(n, new(big.Rat).SetInt(divisor))
	// Never round a fractional storage unit away.
	digits := scale
	if _, fraction, ok := strings.Cut(value, "."); ok {
		digits += len(fraction)
	}
	if strings.ContainsAny(value, "eE/") {
		return fmt.Sprintf("%s %s (%s)", value, d.Unit, code)
	}
	amount := n.FloatString(digits)
	whole, fraction, decimal := strings.Cut(amount, ".")
	sign := ""
	if strings.HasPrefix(whole, "-") {
		sign = "-"
		whole = whole[1:]
	}
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if decimal {
		whole += "." + fraction
	}
	return code + " " + sign + whole
}
