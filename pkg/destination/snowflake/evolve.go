package snowflake

import (
	"context"

	"github.com/bruin-data/ingestr/pkg/destination"
	"github.com/bruin-data/ingestr/pkg/schema"
	"github.com/bruin-data/ingestr/pkg/schemaevolution"
)

func (d *SnowflakeDestination) MaxDecimalPrecision() int {
	return 38
}

// NormalizeSchemaEvolutionSourceColumn compares the physical types returned by
// DESCRIBE TABLE for columns created by the Snowflake dialect.
func (d *SnowflakeDestination) NormalizeSchemaEvolutionSourceColumn(source, dest schema.Column) schema.Column {
	switch source.DataType {
	case schema.TypeUUID:
		source.DataType = schema.TypeString
		source.MaxLength = 36
	case schema.TypeString:
		// Bare VARCHAR defaults to 16 MiB. A narrower destination still needs widening.
		if source.MaxLength == 0 && dest.DataType == schema.TypeString && dest.MaxLength >= 16777216 {
			source.MaxLength = dest.MaxLength
		}
	case schema.TypeArray:
		// An unstructured ARRAY has no declared element type.
		if dest.DataType == schema.TypeArray && dest.ArrayType == schema.TypeUnknown {
			source.ArrayType = schema.TypeUnknown
		}
	}
	return source
}

// ApplySchemaEvolution renders the abstract schema-change plan into this
// destination's DDL using the local dialect and applies each statement.
func (d *SnowflakeDestination) ApplySchemaEvolution(ctx context.Context, table string, comparison *schemaevolution.SchemaComparison) ([]string, error) {
	return destination.ApplyEvolution(ctx, d, &Dialect{}, table, comparison)
}

// SupportsColumnTypeChanges reports whether this destination can change a column's type.
func (d *SnowflakeDestination) SupportsColumnTypeChanges() bool {
	return (&Dialect{}).SupportsAlterType()
}
