package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type rawRow struct {
	Form         string
	Name         string
	Signature    string
	Faults       []string
	Tier         string
	Capabilities string
	Effect       bool
	Futures      bool
	Iterator     bool
	Unordered    bool
	Standalone   bool
	Eligible     bool
	Ref          bool
}

type stubItem struct {
	Name       string
	Owner      string // e.g. "Decimal", "r::Clock", "Map", ""
	Member     string // e.g. "fromInt", "sleep", "get", ""
	Kind       string // "type", "error", "function", "type_method", "method", "field"
	Signatures []string
	Faults     []string
	Notes      []string
	Doc        string
	ReturnType string
	Params     []string
	InsertText string
}

// Curated human descriptions layered over the compiler-extracted metadata.
var curatedDocs = map[string]string{
	"Int":                    "64-bit signed integer. `/` truncates toward zero; `%` takes the dividend's sign.",
	"Int8":                   "8-bit signed integer. Widens automatically to wider integer types.",
	"Int16":                  "16-bit signed integer. Widens automatically to wider integer types.",
	"Int32":                  "32-bit signed integer. Widens automatically to `Int`.",
	"Int64":                  "64-bit signed integer alias for `Int`.",
	"Float":                  "IEEE-754 binary64 floating-point number.",
	"Decimal":                "Exact base-10 decimal arithmetic preserving written scale.",
	"Bool":                   "Boolean value (`true` or `false`). Logical operators are `and`, `or`, `not`.",
	"Byte":                   "Unsigned 8-bit byte holding values 0..255.",
	"BitSet":                 "64-bit bitset printed as `0x` + 16 lowercase hex digits. Can key a dictionary.",
	"String":                 "Immutable UTF-8 string. Counts and slices operate on UTF-8 byte offsets.",
	"Date":                   "Calendar date written as `dYYYY-MM-DD`.",
	"Time":                   "Time of day written as `tHH:MM:SS(.frac)`. Wraps at midnight under `+`/`-` Duration.",
	"DateTime":               "Instant in time (UTC / offset ISO-8601). Supports `+ Duration` and `- DateTime -> Duration`.",
	"Duration":               "Signed duration written with unit suffix (`ns`, `us`, `ms`, `s`, `m`, `h`, `d`).",
	"UUId":                   "Universally unique identifier (UUID).",
	"Error!":                 "Base error value carrying stack history for error inspection.",
	"r::Clock":               "Standard library clock for reading time and sleeping.",
	"r::Random":              "Standard library pseudo-random number generator (value semantics: copy on pass/assign).",
	"print":                  "Writes `value` followed by a newline to stdout.",
	"log":                    "Writes `value` followed by a newline to stderr (controlled by `RITCHIE_LOG_LEVEL`).",
	"r::report":              "Formats and reports an unrecovered `Error!` to stderr.",
	"format":                 "Formats values into a `String`.",
	"range":                  "Lazy integer/decimal/temporal progression for `for ... in range(...)` loops without allocating an array.",
	"count":                  "Returns element count (array/dictionary) or UTF-8 byte length (String).",
	"contains":               "Reports whether a string, byte slice, or array contains a target value.",
	"indexOf":                "Finds the first position of a target in a string/bytes (`(Int, Bool)`) or array (`Int?`).",
	"first":                  "Returns the first element of an array, or `none` if empty.",
	"last":                   "Returns the last element of an array, or `none` if empty.",
	"append":                 "Returns a copy of the array with an element appended (mutates in place when assigned back: `xs = append(xs, v)`).",
	"insert":                 "Returns a copy of the array with an element inserted at index `i`.",
	"removeAt":               "Returns a copy of the array with the element at index `i` removed.",
	"concat":                 "Returns the concatenation of two arrays.",
	"reverse":                "Returns a reversed copy of an array.",
	"sort":                   "Returns a sorted copy of an array (assign back: `xs = sort(xs)`).",
	"fill":                   "Creates an array of `n` copies of a value.",
	"has":                    "Reports whether dictionary `d` contains key `k`.",
	"[K: V].get":             "Looks up key `k` in dictionary, returning `V?` (`none` if absent).",
	"keys":                   "Returns all keys of dictionary `d` in unspecified order.",
	"values":                 "Returns all values of dictionary `d` in unspecified order.",
	"remove":                 "Returns a copy of dictionary `d` with key `k` removed.",
	"zip":                    "Combines parallel key and value arrays into a dictionary `[K: V]`.",
	"unzip":                  "Splits a dictionary `[K: V]` into `(K[], V[])`.",
	"isEmpty":                "Reports whether a string or byte array has length 0.",
	"startsWith":             "Reports whether a string or byte array begins with a prefix.",
	"endsWith":               "Reports whether a string or byte array ends with a suffix.",
	"toUpper":                "Returns an uppercase copy of `String` (Unicode-aware).",
	"toLower":                "Returns a lowercase copy of `String` (Unicode-aware).",
	"trim":                   "Returns a copy of `String` with leading and trailing whitespace removed.",
	"replace":                "Returns a copy of `String` with occurrences of `old` replaced by `new`.",
	"split":                  "Splits a `String` on separator, keeping empty fields (`split(s, \"\")` yields Unicode characters).",
	"join":                   "Joins an array of strings with a separator.",
	"String.isRuneBoundary":  "Reports whether byte offset `i` lies on a valid UTF-8 character boundary.",
	"abs":                    "Returns the absolute value of a number.",
	"min":                    "Returns the minimum of one or more ordered values.",
	"max":                    "Returns the maximum of one or more ordered values.",
	"r::Clock.sleep":         "Suspends the caller for duration `d`.",
	"r::Clock.time":          "Returns the current `DateTime`.",
	"r::Clock.withOffset":    "Returns a `r::Clock` configured with the given UTC offset.",
	"r::Clock.offset":        "Returns the UTC offset of the clock.",
	"r::Random.new":          "Creates a new unseeded random number generator.",
	"r::Random.seed":         "Creates a deterministic random generator seeded by 32 bytes.",
	"r::Random.bits":         "Draws a random 64-bit `BitSet`.",
	"r::Random.ratio":        "Draws a uniform random `Float` in `[0, 1)`.",
	"r::Random.range":        "Draws a uniform random `Int` in `[from, to)`.",
	"Unavailable!":           "Remote catalog error: service unavailable (call changed nothing).",
	"Rejected!":              "Remote catalog error: service rejected the call (call changed nothing).",
	"Unverified!":            "Remote catalog error: write outcome unknown (may or may not have happened).",
	"Conflict!":              "Remote catalog error: conflict detected (call changed nothing).",
	"Unmodified!":            "Remote catalog error: resource unmodified (call changed nothing).",
	"Cancelled!":             "Remote catalog error: time budget exhausted or call cancelled.",
	"DivisionByZero!":        "Catalog error: division or remainder by zero.",
	"OutOfRange!":            "Catalog error: index, slice, or numeric conversion out of range.",
	"MissingKey!":            "Catalog error: dictionary lookup `d[k]` for an absent key.",
	"Malformed!":             "Catalog error: invalid parse format, UTF-8 bytes, or HTTP payload.",
	"InvalidStringBoundary!": "Catalog error: string slice boundary falls inside a multi-byte UTF-8 character.",
	"LengthMismatch!":        "Catalog error: mismatched array lengths (e.g. `zip`).",
	"NotFound!":              "Catalog error: requested item not found.",
	"Duplicate!":             "Catalog error: duplicate key or entry.",
	"Frozen!":                "Catalog error: attempted mutation of a frozen resource.",
}

func main() {
	var (
		srcFile = flag.String("src", "", "path to Ritchie compiler's src/internal/builtin/builtin.go")
		gitRepo = flag.String("git-repo", "", "path to git repo containing Ritchie compiler source")
		gitRef  = flag.String("git-ref", "origin/main", "git ref to read src/internal/builtin/builtin.go from")
		outDir  = flag.String("out", "internal/analysis", "output directory for builtins_gen.go and stubs/")
	)
	flag.Parse()

	var sourceBytes []byte
	var err error
	var originDesc string

	switch {
	case *srcFile != "":
		sourceBytes, err = os.ReadFile(*srcFile)
		originDesc = *srcFile
	case *gitRepo != "":
		cmd := exec.Command("git", "-C", *gitRepo, "show", *gitRef+":src/internal/builtin/builtin.go")
		sourceBytes, err = cmd.Output()
		originDesc = fmt.Sprintf("%s (%s)", *gitRef, "src/internal/builtin/builtin.go")
	default:
		fmt.Fprintln(os.Stderr, "usage: gen-builtins -src <builtin.go> [-out internal/analysis]")
		fmt.Fprintln(os.Stderr, "   or: gen-builtins -git-repo <repo> [-git-ref origin/main] [-out internal/analysis]")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "read compiler builtin.go: %v\n", err)
		os.Exit(1)
	}

	rows, err := extractRows(sourceBytes)
	if err != nil {
		fmt.Fprintf(os.Stderr, "parse builtin.go: %v\n", err)
		os.Exit(1)
	}

	cat := buildCatalog(rows)

	if err := os.MkdirAll(filepath.Join(*outDir, "stubs"), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir stubs: %v\n", err)
		os.Exit(1)
	}

	goCode, err := renderBuiltinsGo(cat, originDesc)
	if err != nil {
		fmt.Fprintf(os.Stderr, "render builtins_gen.go: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(*outDir, "builtins_gen.go"), goCode, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write builtins_gen.go: %v\n", err)
		os.Exit(1)
	}

	builtinRI, rRI := renderStubFiles(cat, originDesc)
	if err := os.WriteFile(filepath.Join(*outDir, "stubs", "builtin.ri"), []byte(builtinRI), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write stubs/builtin.ri: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(*outDir, "stubs", "r.ri"), []byte(rRI), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write stubs/r.ri: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Generated builtins from %s:\n", originDesc)
	fmt.Printf("  types: %d, errors: %d, functions: %d, static methods: %d, instance methods: %d, fields: %d\n",
		len(cat.Types), len(cat.Errors), len(cat.Functions), countMapItems(cat.StaticMethods), countMapItems(cat.InstanceMethods), countMapItems(cat.Fields))
}

func countMapItems(m map[string][]*stubItem) int {
	n := 0
	for _, xs := range m {
		n += len(xs)
	}
	return n
}

func extractRows(src []byte) ([]rawRow, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "builtin.go", src, 0)
	if err != nil {
		return nil, err
	}

	// Collect local string-slice helper vars (e.g. outOfRange = []string{"OutOfRange!"})
	stringSliceVars := map[string][]string{}
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
				continue
			}
			if ss, ok := extractStringSlice(vs.Values[0]); ok {
				stringSliceVars[vs.Names[0].Name] = ss
			}
		}
	}

	var rows []rawRow
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Names) != 1 || vs.Names[0].Name != "Rows" || len(vs.Values) != 1 {
				continue
			}
			cl, ok := vs.Values[0].(*ast.CompositeLit)
			if !ok {
				continue
			}
			for _, elt := range cl.Elts {
				rowLit, ok := elt.(*ast.CompositeLit)
				if !ok {
					continue
				}
				var r rawRow
				for _, kvExpr := range rowLit.Elts {
					kv, ok := kvExpr.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					keyIdent, ok := kv.Key.(*ast.Ident)
					if !ok {
						continue
					}
					switch keyIdent.Name {
					case "Form":
						if id, ok := kv.Value.(*ast.Ident); ok {
							r.Form = id.Name
						}
					case "Name":
						r.Name = extractStringLit(kv.Value)
					case "Signature":
						r.Signature = extractStringLit(kv.Value)
					case "Faults":
						if ss, ok := extractStringSlice(kv.Value); ok {
							r.Faults = ss
						} else if id, ok := kv.Value.(*ast.Ident); ok {
							r.Faults = append([]string{}, stringSliceVars[id.Name]...)
						}
					case "Tier":
						if id, ok := kv.Value.(*ast.Ident); ok {
							r.Tier = id.Name
						}
					case "Capabilities":
						if id, ok := kv.Value.(*ast.Ident); ok {
							r.Capabilities = id.Name
						} else {
							r.Capabilities = "custom"
						}
					case "Effect":
						r.Effect = isTrueIdent(kv.Value)
					case "Futures":
						r.Futures = isTrueIdent(kv.Value)
					case "Iterator":
						r.Iterator = isTrueIdent(kv.Value)
					case "Unordered":
						r.Unordered = isTrueIdent(kv.Value)
					case "Standalone":
						r.Standalone = isTrueIdent(kv.Value)
					case "Eligible":
						r.Eligible = isTrueIdent(kv.Value)
					case "Ref":
						r.Ref = isTrueIdent(kv.Value)
					}
				}
				if r.Form != "" && r.Name != "" {
					rows = append(rows, r)
				}
			}
		}
	}
	return rows, nil
}

func extractStringLit(e ast.Expr) string {
	bl, ok := e.(*ast.BasicLit)
	if !ok || bl.Kind != token.STRING {
		return ""
	}
	s, err := strconv.Unquote(bl.Value)
	if err != nil {
		return ""
	}
	return s
}

func extractStringSlice(e ast.Expr) ([]string, bool) {
	cl, ok := e.(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	var out []string
	for _, elt := range cl.Elts {
		s := extractStringLit(elt)
		if s == "" {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func isTrueIdent(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == "true"
}

type catalog struct {
	Types           []*stubItem
	StdlibTypes     []*stubItem // r::Clock, r::Random
	Errors          []*stubItem
	Functions       []*stubItem // free functions
	StdlibFunctions []*stubItem // r::report
	StaticMethods   map[string][]*stubItem
	InstanceMethods map[string][]*stubItem
	Fields          map[string][]*stubItem
}

func buildCatalog(rows []rawRow) *catalog {
	cat := &catalog{
		StaticMethods:   map[string][]*stubItem{},
		InstanceMethods: map[string][]*stubItem{},
		Fields:          map[string][]*stubItem{},
	}

	funcByName := map[string]*stubItem{}
	staticByKey := map[string]*stubItem{}
	methodByKey := map[string]*stubItem{}

	for _, r := range rows {
		switch r.Form {
		case "TypeRow":
			it := &stubItem{
				Name: r.Name,
				Kind: "type",
				Doc:  buildTypeDoc(r),
			}
			if strings.HasPrefix(r.Name, "r::") {
				it.Owner = "r"
				it.Member = strings.TrimPrefix(r.Name, "r::")
				cat.StdlibTypes = append(cat.StdlibTypes, it)
			} else {
				cat.Types = append(cat.Types, it)
			}

		case "ErrorRow":
			it := &stubItem{
				Name: r.Name,
				Kind: "error",
				Doc:  buildErrorDoc(r),
			}
			cat.Errors = append(cat.Errors, it)

		case "Field":
			owner, member, ok := strings.Cut(r.Name, ".")
			if !ok {
				continue
			}
			retType := extractReturnType(r.Signature)
			it := &stubItem{
				Name:       member,
				Owner:      owner,
				Member:     member,
				Kind:       "field",
				Signatures: []string{r.Signature},
				ReturnType: retType,
				Doc:        fmt.Sprintf("Read-only built-in field `%s`.", r.Signature),
			}
			cat.Fields[owner] = append(cat.Fields[owner], it)

		case "Function":
			it, exists := funcByName[r.Name]
			if !exists {
				it = &stubItem{
					Name: r.Name,
					Kind: "function",
				}
				if strings.HasPrefix(r.Name, "r::") {
					it.Owner = "r"
					it.Member = strings.TrimPrefix(r.Name, "r::")
					cat.StdlibFunctions = append(cat.StdlibFunctions, it)
				} else {
					cat.Functions = append(cat.Functions, it)
				}
				funcByName[r.Name] = it
			}
			mergeCallable(it, r)

		case "TypeMethod":
			owner, member, ok := splitOwnerMember(r.Name)
			if !ok {
				continue
			}
			key := owner + "." + member
			it, exists := staticByKey[key]
			if !exists {
				it = &stubItem{
					Name:   member,
					Owner:  owner,
					Member: member,
					Kind:   "type_method",
				}
				cat.StaticMethods[owner] = append(cat.StaticMethods[owner], it)
				staticByKey[key] = it
			}
			mergeCallable(it, r)

		case "Method":
			owner, member, ok := splitOwnerMember(r.Name)
			if !ok {
				continue
			}
			if owner == "[K: V]" {
				owner = "Map"
			}
			key := owner + "." + member
			it, exists := methodByKey[key]
			if !exists {
				it = &stubItem{
					Name:   member,
					Owner:  owner,
					Member: member,
					Kind:   "method",
				}
				cat.InstanceMethods[owner] = append(cat.InstanceMethods[owner], it)
				methodByKey[key] = it
			}
			mergeCallable(it, r)
		}
	}

	// Finalize docs, params, and snippets for all callables
	finalize := func(it *stubItem, lookupKey string) {
		it.Doc = buildCallableDoc(lookupKey, it)
		if len(it.Signatures) > 0 {
			it.Params = extractParams(it.Signatures[0])
			it.ReturnType = extractReturnType(it.Signatures[0])
			callName := it.Name
			if it.Member != "" {
				callName = it.Member
			}
			it.InsertText = buildSnippet(callName, it.Params)
		}
	}
	for _, it := range cat.Functions {
		finalize(it, it.Name)
	}
	for _, it := range cat.StdlibFunctions {
		finalize(it, it.Name)
	}
	for owner, list := range cat.StaticMethods {
		for _, it := range list {
			finalize(it, owner+"."+it.Member)
		}
	}
	for owner, list := range cat.InstanceMethods {
		for _, it := range list {
			key := owner + "." + it.Member
			if owner == "Map" {
				key = "[K: V]." + it.Member
			}
			finalize(it, key)
		}
	}

	return cat
}

func splitOwnerMember(full string) (string, string, bool) {
	idx := strings.LastIndex(full, ".")
	if idx <= 0 || idx >= len(full)-1 {
		return "", "", false
	}
	return full[:idx], full[idx+1:], true
}

func mergeCallable(it *stubItem, r rawRow) {
	if r.Signature != "" && !containsStr(it.Signatures, r.Signature) {
		it.Signatures = append(it.Signatures, r.Signature)
	}
	for _, f := range r.Faults {
		if !containsStr(it.Faults, f) {
			it.Faults = append(it.Faults, f)
		}
	}
	addNote := func(s string) {
		if !containsStr(it.Notes, s) {
			it.Notes = append(it.Notes, s)
		}
	}
	if r.Effect {
		addNote("Effect: synchronizes pending futures before running.")
	}
	if r.Futures {
		addNote("Future-preserving: does not force pending future elements.")
	}
	if r.Iterator {
		addNote("Iterator source: used in `for ... in` loops without allocating an array.")
	}
	if r.Unordered {
		addNote("Unordered: dictionary iteration order is unspecified.")
	}
	if r.Ref {
		addNote("Mutates receiver state (`self`).")
	}
}

func buildTypeDoc(r rawRow) string {
	var parts []string
	if d, ok := curatedDocs[r.Name]; ok {
		parts = append(parts, d)
	} else {
		parts = append(parts, fmt.Sprintf("Built-in Ritchie type `%s`.", r.Name))
	}
	switch r.Capabilities {
	case "ordinal":
		parts = append(parts, "Capabilities: value-copied, equality (`==`), ordered (`<`, `sort`), constant-capable.")
	case "nominal":
		parts = append(parts, "Capabilities: value-copied, equality (`==`), constant-capable.")
	case "record":
		parts = append(parts, "Capabilities: record value, structural equality.")
	case "opaque":
		parts = append(parts, "Capabilities: opaque value type.")
	}
	return strings.Join(parts, " ")
}

func buildErrorDoc(r rawRow) string {
	var parts []string
	if d, ok := curatedDocs[r.Name]; ok {
		parts = append(parts, d)
	} else {
		parts = append(parts, fmt.Sprintf("Built-in catalog error `%s`.", r.Name))
	}
	if r.Tier == "Runtime" {
		parts = append(parts, "Tier: runtime/remote (may be raised by any service call; never listed in `-> T | ...` contracts).")
	} else if r.Eligible {
		parts = append(parts, "Tier: catalog (eligible for constant evaluation errors; never listed in `-> T | ...` contracts).")
	} else {
		parts = append(parts, "Tier: catalog (never listed in `-> T | ...` contracts).")
	}
	return strings.Join(parts, " ")
}

func buildCallableDoc(key string, it *stubItem) string {
	var parts []string
	if d, ok := curatedDocs[key]; ok {
		parts = append(parts, d)
	}
	if len(it.Faults) > 0 {
		parts = append(parts, "May raise: `"+strings.Join(it.Faults, "`, `")+"`.")
	}
	parts = append(parts, it.Notes...)
	if len(it.Signatures) > 1 {
		parts = append(parts, fmt.Sprintf("Overloads (%d): see stub definition (`M-.`) for all signatures.", len(it.Signatures)))
	}
	return strings.Join(parts, " ")
}

func extractParams(sig string) []string {
	open := strings.Index(sig, "(")
	close := strings.LastIndex(sig, ")")
	// Handle tuple return like `indexOf(String, String) -> (Int, Bool)`
	if arrow := strings.Index(sig, "->"); arrow > 0 {
		close = strings.LastIndex(sig[:arrow], ")")
	}
	if open < 0 || close <= open+1 {
		return nil
	}
	inner := strings.TrimSpace(sig[open+1 : close])
	if inner == "" {
		return nil
	}
	var params []string
	depth := 0
	start := 0
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case ',':
			if depth == 0 {
				params = append(params, strings.TrimSpace(inner[start:i]))
				start = i + 1
			}
		}
	}
	params = append(params, strings.TrimSpace(inner[start:]))
	return params
}

func extractReturnType(sig string) string {
	idx := strings.Index(sig, "->")
	if idx < 0 {
		return ""
	}
	return strings.TrimSpace(sig[idx+2:])
}

func buildSnippet(name string, params []string) string {
	if len(params) == 0 {
		return name + "()"
	}
	var placeholders []string
	for i, p := range params {
		fields := strings.Fields(p)
		label := fmt.Sprintf("arg%d", i+1)
		if len(fields) >= 2 {
			label = fields[len(fields)-1]
		} else if len(fields) == 1 {
			clean := strings.TrimRight(fields[0], ".[]?0123456789")
			if clean != "" {
				label = strings.ToLower(clean[:1]) + clean[1:]
			}
		}
		placeholders = append(placeholders, fmt.Sprintf("${%d:%s}", i+1, label))
	}
	return fmt.Sprintf("%s(%s)", name, strings.Join(placeholders, ", "))
}

func containsStr(xs []string, target string) bool {
	for _, x := range xs {
		if x == target {
			return true
		}
	}
	return false
}

// renderBuiltinsGo produces internal/analysis/builtins_gen.go.
func renderBuiltinsGo(cat *catalog, origin string) ([]byte, error) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "// Code generated by cmd/gen-builtins from %s. DO NOT EDIT.\n\n", origin)
	buf.WriteString("package analysis\n\n")
	buf.WriteString(`type BuiltinItem struct {
	Name       string
	Signature  string
	Overloads  []string
	ReturnType string
	Params     []string
	Faults     []string
	Doc        string
	Kind       string // "type", "function", "method", "field", "error"
	InsertText string
}

`)

	writeItem := func(it *stubItem, sig string) {
		fmt.Fprintf(&buf, "{Name: %q, Signature: %q", it.Name, sig)
		if len(it.Signatures) > 1 {
			fmt.Fprintf(&buf, ", Overloads: %#v", it.Signatures)
		}
		if it.ReturnType != "" {
			fmt.Fprintf(&buf, ", ReturnType: %q", it.ReturnType)
		}
		if len(it.Params) > 0 {
			fmt.Fprintf(&buf, ", Params: %#v", it.Params)
		}
		if len(it.Faults) > 0 {
			fmt.Fprintf(&buf, ", Faults: %#v", it.Faults)
		}
		if it.Doc != "" {
			fmt.Fprintf(&buf, ", Doc: %q", it.Doc)
		}
		kind := it.Kind
		if kind == "type_method" {
			kind = "method"
		}
		fmt.Fprintf(&buf, ", Kind: %q", kind)
		if it.InsertText != "" {
			fmt.Fprintf(&buf, ", InsertText: %q", it.InsertText)
		}
		buf.WriteString("}")
	}

	// BuiltinTypes
	buf.WriteString("var BuiltinTypes = map[string]BuiltinItem{\n")
	for _, it := range cat.Types {
		fmt.Fprintf(&buf, "\t%q: ", it.Name)
		writeItem(it, "type "+it.Name)
		buf.WriteString(",\n")
	}
	buf.WriteString("}\n\n")

	// CatalogErrors
	buf.WriteString("var CatalogErrors = map[string]BuiltinItem{\n")
	for _, it := range cat.Errors {
		fmt.Fprintf(&buf, "\t%q: ", it.Name)
		writeItem(it, "error "+it.Name+" (catalog)")
		buf.WriteString(",\n")
	}
	buf.WriteString("}\n\n")

	// BuiltinFunctions
	buf.WriteString("var BuiltinFunctions = map[string]BuiltinItem{\n")
	for _, it := range cat.Functions {
		fmt.Fprintf(&buf, "\t%q: ", it.Name)
		sig := primarySignature(it)
		writeItem(it, sig)
		buf.WriteString(",\n")
	}
	buf.WriteString("}\n\n")

	// StdlibModuleMembers (`r::`)
	buf.WriteString("var StdlibModuleMembers = map[string][]BuiltinItem{\n\t\"r\": {\n")
	for _, it := range cat.StdlibTypes {
		cp := *it
		cp.Name = it.Member
		buf.WriteString("\t\t")
		writeItem(&cp, it.Name)
		buf.WriteString(",\n")
	}
	for _, it := range cat.StdlibFunctions {
		cp := *it
		cp.Name = it.Member
		buf.WriteString("\t\t")
		writeItem(&cp, primarySignature(it))
		buf.WriteString(",\n")
	}
	buf.WriteString("\t},\n}\n\n")

	// TypeStaticMethods
	buf.WriteString("var TypeStaticMethods = map[string][]BuiltinItem{\n")
	for _, owner := range sortedMapKeys(cat.StaticMethods) {
		fmt.Fprintf(&buf, "\t%q: {\n", owner)
		for _, it := range cat.StaticMethods[owner] {
			buf.WriteString("\t\t")
			writeItem(it, primarySignature(it))
			buf.WriteString(",\n")
		}
		buf.WriteString("\t},\n")
	}
	buf.WriteString("}\n\n")

	// TypeInstanceMethods
	buf.WriteString("var TypeInstanceMethods = map[string][]BuiltinItem{\n")
	for _, owner := range sortedMapKeys(cat.InstanceMethods) {
		fmt.Fprintf(&buf, "\t%q: {\n", owner)
		for _, it := range cat.InstanceMethods[owner] {
			buf.WriteString("\t\t")
			writeItem(it, primarySignature(it))
			buf.WriteString(",\n")
		}
		buf.WriteString("\t},\n")
	}
	buf.WriteString("}\n\n")

	// TypeFields
	buf.WriteString("var TypeFields = map[string][]BuiltinItem{\n")
	for _, owner := range sortedMapKeys(cat.Fields) {
		fmt.Fprintf(&buf, "\t%q: {\n", owner)
		for _, it := range cat.Fields[owner] {
			buf.WriteString("\t\t")
			writeItem(it, primarySignature(it))
			buf.WriteString(",\n")
		}
		buf.WriteString("\t},\n")
	}
	buf.WriteString("}\n")

	return format.Source(buf.Bytes())
}

func primarySignature(it *stubItem) string {
	if len(it.Signatures) == 0 {
		return it.Name
	}
	if len(it.Signatures) == 1 {
		return it.Signatures[0]
	}
	if len(it.Signatures) <= 3 {
		return strings.Join(it.Signatures, " | ")
	}
	return fmt.Sprintf("%s  // (+%d overloads)", it.Signatures[0], len(it.Signatures)-1)
}

func sortedMapKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// renderStubFiles renders readable, valid-Ritchie-highlighted stub files for `M-.` navigation.
func renderStubFiles(cat *catalog, origin string) (builtinRI string, rRI string) {
	var b strings.Builder
	fmt.Fprintf(&b, "// Ritchie Built-in Definitions (read-only generated stub)\n")
	fmt.Fprintf(&b, "// Source: %s\n", origin)
	fmt.Fprintf(&b, "// Regenerate with: make gen-builtins COMPILER_SRC=/path/to/ritchie\n\n")

	// 1. Built-in Types & their fields/methods
	b.WriteString("// =========================================================================\n")
	b.WriteString("// Built-in Types\n")
	b.WriteString("// =========================================================================\n\n")

	for _, t := range cat.Types {
		writeDocComment(&b, t.Doc)
		fields := cat.Fields[t.Name]
		if len(fields) == 0 {
			fmt.Fprintf(&b, "%s {}\n\n", t.Name)
		} else {
			fmt.Fprintf(&b, "%s {\n", t.Name)
			for _, f := range fields {
				fmt.Fprintf(&b, "  %s %s\n", f.ReturnType, f.Name)
			}
			b.WriteString("}\n\n")
		}

		for _, m := range cat.StaticMethods[t.Name] {
			writeCallableStub(&b, t.Name+"."+m.Member, m, "static method")
		}
		for _, m := range cat.InstanceMethods[t.Name] {
			writeCallableStub(&b, t.Name+"."+m.Member, m, "method")
		}
	}

	// Special composite receivers (`Byte[]` static methods, `Map` / `[K: V]` methods)
	if len(cat.StaticMethods["Byte[]"]) > 0 || len(cat.InstanceMethods["Map"]) > 0 {
		b.WriteString("// =========================================================================\n")
		b.WriteString("// Collection & Composite Type Methods\n")
		b.WriteString("// =========================================================================\n\n")
		for _, m := range cat.StaticMethods["Byte[]"] {
			writeCallableStub(&b, "Byte."+m.Member, m, "static method on Byte[]")
		}
		for _, m := range cat.InstanceMethods["Map"] {
			writeCallableStub(&b, "Map."+m.Member, m, "method on [K: V]")
		}
	}

	// 2. Built-in Free Functions
	b.WriteString("// =========================================================================\n")
	b.WriteString("// Built-in Functions\n")
	b.WriteString("// =========================================================================\n\n")
	for _, fn := range cat.Functions {
		writeCallableStub(&b, fn.Name, fn, "built-in function")
	}

	// 3. Built-in Catalog Errors
	b.WriteString("// =========================================================================\n")
	b.WriteString("// Built-in Error Catalog\n")
	b.WriteString("// =========================================================================\n\n")
	for _, e := range cat.Errors {
		writeDocComment(&b, e.Doc)
		fmt.Fprintf(&b, "%s {}\n\n", e.Name)
	}

	// Standard Library `r::` module stub
	var r strings.Builder
	fmt.Fprintf(&r, "// Ritchie Standard Library Module `r::` (read-only generated stub)\n")
	fmt.Fprintf(&r, "// Source: %s\n", origin)
	fmt.Fprintf(&r, "// Regenerate with: make gen-builtins COMPILER_SRC=/path/to/ritchie\n\n")

	for _, st := range cat.StdlibTypes {
		writeDocComment(&r, st.Doc)
		fmt.Fprintf(&r, "%s {}\n\n", st.Member)
		seenMethod := map[string]bool{}
		for _, m := range cat.StaticMethods[st.Name] {
			seenMethod[m.Member] = true
			writeCallableStub(&r, st.Member+"."+m.Member, m, "static method on "+st.Name)
		}
		for _, m := range cat.InstanceMethods[st.Name] {
			if seenMethod[m.Member] {
				continue
			}
			writeCallableStub(&r, st.Member+"."+m.Member, m, "method on "+st.Name)
		}
	}
	for _, fn := range cat.StdlibFunctions {
		writeCallableStub(&r, fn.Member, fn, "stdlib function r::"+fn.Member)
	}

	return b.String(), r.String()
}

func writeDocComment(sb *strings.Builder, doc string) {
	if doc == "" {
		return
	}
	for _, line := range strings.Split(doc, "\n") {
		fmt.Fprintf(sb, "// %s\n", line)
	}
}

func writeCallableStub(sb *strings.Builder, declName string, it *stubItem, kindNote string) {
	if it.Doc != "" {
		writeDocComment(sb, it.Doc)
	}
	if len(it.Signatures) > 1 {
		fmt.Fprintf(sb, "// Overloads (%s):\n", kindNote)
		for _, sig := range it.Signatures {
			fmt.Fprintf(sb, "//   %s\n", sig)
		}
	}
	params := formatStubParams(it.Params)
	ret := ""
	if it.ReturnType != "" {
		ret = " -> " + it.ReturnType
	}
	fmt.Fprintf(sb, "%s(%s)%s {}\n\n", declName, params, ret)
}

func formatStubParams(params []string) string {
	var out []string
	for i, p := range params {
		fields := strings.Fields(p)
		if len(fields) >= 2 {
			out = append(out, p)
			continue
		}
		// Add clean parameter name so Tree-sitter highlights it as valid Ritchie parameter
		typ := strings.TrimSuffix(p, "...")
		name := fmt.Sprintf("arg%d", i+1)
		switch typ {
		case "String":
			name = "s"
		case "Int", "Int8", "Int16", "Int32":
			name = "n"
		case "Float", "Decimal":
			name = "x"
		case "Duration":
			name = "d"
		case "Date":
			name = "date"
		case "Time":
			name = "time"
		case "DateTime":
			name = "dt"
		case "Byte":
			name = "b"
		case "Byte[]":
			name = "bs"
		case "T", "T[]", "T[N]":
			name = "v"
		case "[K: V]":
			name = "dict"
		case "Error!":
			name = "err"
		}
		if i > 0 {
			name = fmt.Sprintf("%s%d", name, i+1)
		}
		out = append(out, typ+" "+name)
	}
	return strings.Join(out, ", ")
}
