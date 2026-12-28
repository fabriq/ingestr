package snowflake

import (
	"testing"

	"github.com/bruin-data/ingestr/pkg/schema"
	"github.com/bruin-data/ingestr/pkg/schemaevolution"
)

func TestSnowflakeFrozenSchemaRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name      string
		source    schema.Column
		described string
		change    bool
	}{
		{"uuid", schema.Column{DataType: schema.TypeUUID}, "VARCHAR(36)", false},
		{"text", schema.Column{DataType: schema.TypeString}, "VARCHAR(16777216)", false},
		{"array", schema.Column{DataType: schema.TypeArray, ArrayType: schema.TypeInt32}, "ARRAY", false},
		{"integer", schema.Column{DataType: schema.TypeInt32}, "NUMBER(38,0)", false},
		{"numeric", schema.Column{DataType: schema.TypeDecimal, Precision: 20, Scale: 10}, "NUMBER(20,10)", false},
		{"json", schema.Column{DataType: schema.TypeJSON}, "VARIANT", false},
		{"timestamp", schema.Column{DataType: schema.TypeTimestampTZ}, "TIMESTAMP_TZ(9)", false},
		{"narrow uuid", schema.Column{DataType: schema.TypeUUID}, "VARCHAR(35)", true},
		{"narrow string", schema.Column{DataType: schema.TypeString}, "VARCHAR(100)", true},
		{"narrow decimal", schema.Column{DataType: schema.TypeDecimal, Precision: 20, Scale: 10}, "NUMBER(20,5)", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := tc.source
			source.Name = "value"
			dest := mapSnowflakeTypeToColumn(tc.described)
			dest.Name = "VALUE"
			d := &SnowflakeDestination{}
			opts := &schemaevolution.CompareOptions{
				MaxDecimalPrecision:   d.MaxDecimalPrecision(),
				NormalizeSourceColumn: d.NormalizeSchemaEvolutionSourceColumn,
			}
			comparison, err := schemaevolution.Compare(
				&schema.TableSchema{Columns: []schema.Column{source}},
				&schema.TableSchema{Columns: []schema.Column{dest}}, opts)
			if err != nil {
				t.Fatal(err)
			}
			if comparison.HasChanges != tc.change {
				t.Fatalf("expected change=%v, got %+v", tc.change, comparison.Changes)
			}
		})
	}
}
