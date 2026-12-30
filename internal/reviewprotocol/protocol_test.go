package reviewprotocol

import (
	"reflect"
	"slices"
	"testing"

	"github.com/francoisnt/jailbox/internal/configapi"
)

// Check the actual wire types, including embedded fields and nested objects.
func TestReviewFields(t *testing.T) {
	var got []configapi.Field
	var walk func(reflect.Type, string)
	walk = func(typ reflect.Type, prefix string) {
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			if f.Anonymous {
				walk(f.Type, prefix)
				continue
			}
			name := prefix + f.Tag.Get("json")
			var kind string
			var child reflect.Type
			switch f.Type {
			case reflect.TypeFor[string]():
				kind = "string"
			case reflect.TypeFor[bool]():
				kind = "boolean"
			case reflect.TypeFor[[]byte]():
				kind = "base64"
			case reflect.TypeFor[map[string][]byte]():
				kind = "map of base64"
			case reflect.TypeFor[map[string]int64]():
				kind = "map of integers"
			default:
				switch f.Type.Kind() {
				case reflect.Struct:
					kind, child = "object", f.Type
				case reflect.Slice:
					kind, child = "array", f.Type.Elem()
				default:
					t.Fatalf("unsupported review field %v", f)
				}
			}
			got = append(got, configapi.Field{Name: name, Type: kind})
			if child != nil {
				walk(child, name+".")
			}
		}
	}
	walk(reflect.TypeFor[Prepared](), "")
	if want := configapi.Public.Outputs["review-prepare"].Fields; !slices.Equal(got, want) {
		t.Fatalf("review-prepare fields %v, declared %v", got, want)
	}
}
