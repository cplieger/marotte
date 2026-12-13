package botfile

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
)

const (
	schemaPath  = "testdata/bot-file.schema.golden"
	schemaRegen = "UPDATE_GOLDEN=1 go test ./internal/botfile/ -run TestSchemaGolden"
)

var (
	//nolint:staticcheck // ST1005: design §17.5's failure sentence, printed as the test's whole message.
	errShapeChanged = errors.New("The Bot file's shape changed: bump botfile.Version (minor for an added kind, leaf, " +
		"operator, value, optional member or widened bound; major for a rename, removal, retype, new meaning or " +
		"narrowed bound) and regenerate " + schemaPath)
	errMinorOnly = errors.New("botfile.Version's minor changed but the Bot file's shape did not: put the version back, " +
		"or change the shape the minor stands for")
	errRegenerate = errors.New("botfile.Version and the Bot file's shape both changed: regenerate " + schemaPath +
		" (" + schemaRegen + ")")
)

// schemaText is the file's shape under version: File's member tree with rule.Spec under it, the enum value sets of
// cat and the published bounds.
func schemaText(version string, cat rule.Catalog) string {
	var b strings.Builder
	fmt.Fprintf(&b, "version %s\n", version)
	writeTree(&b, reflect.TypeFor[File](), "", map[reflect.Type]string{})
	for _, k := range cat.Kinds {
		fmt.Fprintf(&b, "kind %s time=%t fields=%s lists=%s numbers=%s\n", k.Kind, k.Time,
			strings.Join(k.Fields, ","), strings.Join(k.Lists, ","), strings.Join(k.Numbers, ","))
		writeParams(&b, "kind "+string(k.Kind), k.Params)
	}
	for _, l := range cat.Leaves {
		fmt.Fprintf(&b, "leaf %s\n", l.Kind)
		writeParams(&b, "leaf "+string(l.Kind), l.Params)
	}
	fmt.Fprintf(&b, "leaf %s\n", rule.LeafTriggeredBy)
	for _, o := range cat.Ops {
		fmt.Fprintf(&b, "op %s value=%t types=%v\n", o.Op, o.Value, o.Types)
	}
	fmt.Fprintf(&b, "join %s|%s\n", rule.OpAll, rule.OpAny)
	fmt.Fprintf(&b, "holds %v\n", cat.Limits.Holds)
	fmt.Fprintf(&b, "common %s numbers=%s\n", strings.Join(cat.Common, ","), strings.Join(cat.CommonNumbers, ","))
	writeBounds(&b, "rule", cat.Rule)
	writeBounds(&b, "limits", cat.Limits)
	secret := slices.Sorted(maps.Keys(secretKinds))
	fmt.Fprintf(&b, "secret kinds %v\n", secret)
	fmt.Fprintf(&b, "bound id_len %d\n", rule.MaxIDLen)
	fmt.Fprintf(&b, "bound name_units %d\n", marotte.MaxUserChatNameUnits)
	fmt.Fprintf(&b, "bound goal_bytes %d\n", marotte.MaxBotGoalBytes)
	fmt.Fprintf(&b, "bound steering_bytes %d\n", marotte.MaxBotSteeringBytes)
	fmt.Fprintf(&b, "bound file_bytes %d\n", MaxFileBytes)
	return b.String()
}

// writeTree writes each member's JSON path, type and omitempty; a type met again on its own path is written as a
// reference to where it first appeared.
func writeTree(b *strings.Builder, typ reflect.Type, path string, open map[reflect.Type]string) {
	if at, ok := open[typ]; ok {
		fmt.Fprintf(b, "member %s = %s\n", path, at)
		return
	}
	open[typ] = path
	defer delete(open, typ)
	for f := range typ.Fields() {
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		p := strings.TrimPrefix(path+"."+name, ".")
		ft := f.Type
		fmt.Fprintf(b, "member %s %s omitempty=%t\n", p, ft, strings.Contains(opts, "omitempty"))
		for ft.Kind() == reflect.Pointer || ft.Kind() == reflect.Slice {
			if ft.Kind() == reflect.Slice {
				p += "[]"
			}
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Struct {
			writeTree(b, ft, p, open)
		}
	}
}

func writeParams(b *strings.Builder, owner string, params []rule.Param) {
	for _, p := range params {
		named := slices.Sorted(maps.Keys(p.Named))
		values := make([]string, len(named))
		for i, n := range named {
			values[i] = n + "=" + strconv.Itoa(p.Named[n])
		}
		fmt.Fprintf(b, "%s param %s choices=%s range=%d..%d named=%s\n", owner, p.Name,
			strings.Join(p.Choices, "|"), p.Min, p.Max, strings.Join(values, ","))
	}
}

// writeBounds writes v's min_ and max_ members, the bounds a file is checked against.
func writeBounds(b *strings.Builder, owner string, v any) {
	rv := reflect.ValueOf(v)
	for i, f := range slices.Collect(rv.Type().Fields()) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if strings.HasPrefix(name, "min_") || strings.HasPrefix(name, "max_") {
			fmt.Fprintf(b, "bound %s.%s %d\n", owner, name, rv.Field(i).Int())
		}
	}
}

// schemaVerdict holds the shape golden to the version on the first line of each text.
func schemaVerdict(golden, got string) error {
	gv, gTree, _ := strings.Cut(golden, "\n")
	nv, nTree, _ := strings.Cut(got, "\n")
	gMajor, gMinor, _ := strings.Cut(strings.TrimPrefix(gv, "version "), ".")
	nMajor, nMinor, _ := strings.Cut(strings.TrimPrefix(nv, "version "), ".")
	switch {
	case gTree == nTree && (gMajor != nMajor || gMinor == nMinor):
		return nil
	case gTree == nTree:
		return errMinorOnly
	case gv == nv:
		return errShapeChanged
	default:
		return errRegenerate
	}
}

func TestSchemaGolden(t *testing.T) {
	got := schemaText(Version, rule.NewCatalog())
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(schemaPath, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	golden, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("read %s: %v (regenerate: %s)", schemaPath, err, schemaRegen)
	}
	if err := schemaVerdict(string(golden), got); err != nil {
		t.Errorf("%v\ngolden:\n%s\nnow:\n%s", err, golden, got)
	}
}

func TestSchemaVerdict_HoldsEveryShapeChangeToAVersionBump(t *testing.T) {
	withEnum := rule.NewCatalog()
	withEnum.Kinds[0].Params[1].Choices = append(withEnum.Kinds[0].Params[1].Choices, "test_extra")
	withBound := rule.NewCatalog()
	withBound.Rule.MaxPromptBytes++
	base := schemaText("1.0", rule.NewCatalog())
	cases := []struct {
		want error
		name string
		got  string
	}{
		{nil, "the same shape under the same version", base},
		{errShapeChanged, "a new enum value under the same version", schemaText("1.0", withEnum)},
		{errShapeChanged, "a moved bound under the same version", schemaText("1.0", withBound)},
		{errMinorOnly, "a new minor with the same shape", schemaText("1.1", rule.NewCatalog())},
		{nil, "a new major with the same shape", schemaText("2.0", rule.NewCatalog())},
		{errRegenerate, "a new enum value under a new minor, golden not regenerated", schemaText("1.1", withEnum)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := schemaVerdict(base, tc.got); !errors.Is(err, tc.want) {
				t.Errorf("verdict = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestSchemaText_ATestOnlySecretKindChangesTheShape(t *testing.T) {
	base := schemaText("1.0", rule.NewCatalog())
	withTestSecretKind(t)
	if err := schemaVerdict(base, schemaText("1.0", rule.NewCatalog())); !errors.Is(err, errShapeChanged) {
		t.Errorf("verdict = %v, want %v", err, errShapeChanged)
	}
}
