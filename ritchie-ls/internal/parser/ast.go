package parser

type Span struct {
	Start int
	End   int
}

func (s Span) Contains(offset int) bool {
	return offset >= s.Start && offset <= s.End
}

type DeclKind int

const (
	DeclFunction DeclKind = iota
	DeclService
	DeclServiceMethod
	DeclStruct
	DeclMethod
	DeclEnum
	DeclError
	DeclTypeAlias
	DeclConstant
)

type Param struct {
	Name        string
	NameSpan    Span
	Type        string
	TypeSpan    Span
	DefaultText string
	Span        Span
}

type Field struct {
	Name        string
	NameSpan    Span
	Type        string
	TypeSpan    Span
	DefaultText string
	Span        Span
}

type EnumMember struct {
	Name     string
	NameSpan Span
	Span     Span
}

type LocalVar struct {
	Name      string
	NameSpan  Span
	Type      string
	ScopeSpan Span // enclosing block/function span
	IsParam   bool
	IsLoopVar bool
	IsBinding bool // handle binding
}

type Decl struct {
	Kind        DeclKind
	Name        string   // e.g. "price", "@Catalog", "Missing!", "Point", "main"
	Receiver    string   // e.g. "@Catalog" for @Catalog.price, "Point" for Point.shift
	FullName    string   // e.g. "@Catalog.price", "Point.shift", "main"
	NameSpan    Span     // selection range (identifier itself)
	Span        Span     // full declaration span
	BodySpan    Span     // body '{ ... }' span if any
	Doc         string   // leading/inline comments
	Params      []Param
	ReturnType  string   // e.g. "Decimal", "(Int, Bool)", "none", ""
	Errors      []string // e.g. ["Missing!"]
	Fields      []Field
	EnumMembers []EnumMember
	AliasType   string // for TypeAlias or Constant type
	ValueText   string // for Constant
	Locals      []LocalVar
}

type File struct {
	Source string
	Tokens []Token
	Decls  []*Decl
}
