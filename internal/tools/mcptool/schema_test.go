package mcptool

import (
	"fmt"
	"strings"
	"testing"
)

func TestSchemaReferenceBombIsRefused(t *testing.T) {
	var defs []string
	for i := range 30 {
		next := fmt.Sprintf(`{"$ref":"#/$defs/d%d"}`, i+1)
		defs = append(defs, fmt.Sprintf(`"d%d":{"allOf":[%s,%s]}`, i, next, next))
	}
	defs = append(defs, `"d30":{}`)
	schema := `{"$defs":{` + strings.Join(defs, ",") + `},"$ref":"#/$defs/d0"}`
	if _, err := compileSchema([]byte(schema)); err == nil {
		t.Fatal("accepted an exponential schema")
	}
}

func TestSchemaCannotLoadOtherFiles(t *testing.T) {
	for _, schema := range []string{
		`{"$ref":"file:///etc/passwd"}`,
		`{"$ref":"https://example.com/s.json"}`,
		`not json`,
	} {
		if _, err := compileSchema([]byte(schema)); err == nil {
			t.Errorf("compiled %s", schema)
		}
	}
}
