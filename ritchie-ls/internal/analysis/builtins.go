package analysis

type BuiltinItem struct {
	Name       string
	Signature  string
	ReturnType string
	Params     []string
	Doc        string
	Kind       string // "type", "function", "method", "service", "error"
	InsertText string
}

var BuiltinTypes = map[string]BuiltinItem{
	"Int":      {Name: "Int", Signature: "type Int", Doc: "64-bit signed integer. `/` truncates toward zero; `%` takes the dividend's sign.", Kind: "type"},
	"Int8":     {Name: "Int8", Signature: "type Int8", Doc: "8-bit signed integer. Widens to wider integer types.", Kind: "type"},
	"Int16":    {Name: "Int16", Signature: "type Int16", Doc: "16-bit signed integer. Widens to wider integer types.", Kind: "type"},
	"Int32":    {Name: "Int32", Signature: "type Int32", Doc: "32-bit signed integer. Widens to `Int`.", Kind: "type"},
	"Float":    {Name: "Float", Signature: "type Float", Doc: "IEEE-754 binary64 floating-point number.", Kind: "type"},
	"Decimal":  {Name: "Decimal", Signature: "type Decimal", Doc: "Exact base-10 decimal arithmetic preserving written scale.", Kind: "type"},
	"Bool":     {Name: "Bool", Signature: "type Bool", Doc: "Boolean value (`true` or `false`). Operators: `and`, `or`, `not`.", Kind: "type"},
	"String":   {Name: "String", Signature: "type String", Doc: "Immutable UTF-8 string. Counts and slices use UTF-8 byte offsets.", Kind: "type"},
	"Byte":     {Name: "Byte", Signature: "type Byte", Doc: "Unsigned byte holding 0..255.", Kind: "type"},
	"Date":     {Name: "Date", Signature: "type Date", Doc: "Calendar date literal `dYYYY-MM-DD`. Methods: `addDays`, `addMonths`, `addYears`, `daysUntil`.", Kind: "type"},
	"Time":     {Name: "Time", Signature: "type Time", Doc: "Time of day literal `tHH:MM:SS(.frac)`. Wraps at midnight under `+`/`-` Duration.", Kind: "type"},
	"DateTime": {Name: "DateTime", Signature: "type DateTime", Doc: "UTC instant (ISO-8601). Supports `+ Duration`, `- DateTime -> Duration`, and `.withOffset(d)`.", Kind: "type"},
	"Duration": {Name: "Duration", Signature: "type Duration", Doc: "Signed duration literal (`ns`, `us`, `ms`, `s`, `m`, `h`, `d`). Dividing two Durations yields `Float`.", Kind: "type"},
	"BitSet":   {Name: "BitSet", Signature: "type BitSet", Doc: "64-bit bitset printed as `0x` + 16 hex digits. Can key a dictionary.", Kind: "type"},
}

// TypeStaticMethods lists static methods called as Type.method(...)
var TypeStaticMethods = map[string][]BuiltinItem{
	"Int": {
		{Name: "fromString", Signature: "Int.fromString(String s) -> Int", ReturnType: "Int", Params: []string{"String s"}, Doc: "Parses an integer string (optional sign + digits). Raises `Malformed!` on invalid input.", Kind: "method", InsertText: "fromString(${1:s})"},
		{Name: "fromFloat", Signature: "Int.fromFloat(Float x) -> Int", ReturnType: "Int", Params: []string{"Float x"}, Doc: "Converts a `Float` to `Int`, truncating toward zero.", Kind: "method", InsertText: "fromFloat(${1:x})"},
		{Name: "fromByte", Signature: "Int.fromByte(Byte b) -> Int", ReturnType: "Int", Params: []string{"Byte b"}, Doc: "Converts a `Byte` (0..255) to `Int`.", Kind: "method", InsertText: "fromByte(${1:b})"},
	},
	"Float": {
		{Name: "fromInt", Signature: "Float.fromInt(Int n) -> Float", ReturnType: "Float", Params: []string{"Int n"}, Doc: "Converts an `Int` to `Float`.", Kind: "method", InsertText: "fromInt(${1:n})"},
	},
	"Decimal": {
		{Name: "fromInt", Signature: "Decimal.fromInt(Int n) -> Decimal", ReturnType: "Decimal", Params: []string{"Int n"}, Doc: "Converts an `Int` to an exact `Decimal`.", Kind: "method", InsertText: "fromInt(${1:n})"},
	},
	"Byte": {
		{Name: "fromInt", Signature: "Byte.fromInt(Int n) -> Byte", ReturnType: "Byte", Params: []string{"Int n"}, Doc: "Converts an `Int` in 0..255 to `Byte`.", Kind: "method", InsertText: "fromInt(${1:n})"},
	},
	"String": {
		{Name: "fromBytes", Signature: "String.fromBytes(Byte[] bs) -> String", ReturnType: "String", Params: []string{"Byte[] bs"}, Doc: "Decodes UTF-8 bytes into a `String`. Raises `Malformed!` on invalid UTF-8.", Kind: "method", InsertText: "fromBytes(${1:bs})"},
	},
	"DateTime": {
		{Name: "fromUnix", Signature: "DateTime.fromUnix(Int n) -> DateTime", ReturnType: "DateTime", Params: []string{"Int n"}, Doc: "Instant `n` seconds after 1970-01-01T00:00:00Z.", Kind: "method", InsertText: "fromUnix(${1:n})"},
	},
	"r::Clock": {
		{Name: "sleep", Signature: "r::Clock.sleep(Duration d)", ReturnType: "", Params: []string{"Duration d"}, Doc: "Suspends the caller for duration `d`. Waits for pending service calls in the caller.", Kind: "method", InsertText: "sleep(${1:50ms})"},
		{Name: "time", Signature: "r::Clock.time() -> DateTime", ReturnType: "DateTime", Params: nil, Doc: "Returns the current `DateTime`.", Kind: "method", InsertText: "time()"},
	},
	"r::Random": {
		{Name: "new", Signature: "r::Random.new() -> r::Random", ReturnType: "r::Random", Params: nil, Doc: "Creates a new unseeded random number generator.", Kind: "method", InsertText: "new()"},
		{Name: "seed", Signature: "r::Random.seed(Byte[32] s) -> r::Random", ReturnType: "r::Random", Params: []string{"Byte[32] s"}, Doc: "Creates a deterministic random generator from a 32-byte seed.", Kind: "method", InsertText: "seed(${1:s})"},
	},
}

// TypeInstanceMethods lists instance methods on built-in types and dictionaries.
var TypeInstanceMethods = map[string][]BuiltinItem{
	"DateTime": {
		{Name: "withOffset", Signature: "DateTime.withOffset(Duration offset) -> DateTime", ReturnType: "DateTime", Params: []string{"Duration offset"}, Doc: "Returns the same instant formatted with UTC offset `offset` (e.g. `330m` for `+05:30`).", Kind: "method", InsertText: "withOffset(${1:330m})"},
	},
	"Date": {
		{Name: "addDays", Signature: "Date.addDays(Int n) -> Date", ReturnType: "Date", Params: []string{"Int n"}, Doc: "Adds `n` calendar days to the date.", Kind: "method", InsertText: "addDays(${1:n})"},
		{Name: "addMonths", Signature: "Date.addMonths(Int n) -> Date", ReturnType: "Date", Params: []string{"Int n"}, Doc: "Adds `n` months, clamping day-of-month if needed.", Kind: "method", InsertText: "addMonths(${1:n})"},
		{Name: "addYears", Signature: "Date.addYears(Int n) -> Date", ReturnType: "Date", Params: []string{"Int n"}, Doc: "Adds `n` years to the date.", Kind: "method", InsertText: "addYears(${1:n})"},
		{Name: "daysUntil", Signature: "Date.daysUntil(Date other) -> Int", ReturnType: "Int", Params: []string{"Date other"}, Doc: "Returns the signed number of days until `other`.", Kind: "method", InsertText: "daysUntil(${1:other})"},
	},
	"Time": {
		{Name: "until", Signature: "Time.until(Time other) -> Duration", ReturnType: "Duration", Params: []string{"Time other"}, Doc: "Forward duration until `other` (wrapping across midnight).", Kind: "method", InsertText: "until(${1:other})"},
	},
	"r::Random": {
		{Name: "range", Signature: "r::Random.range(Int lo, Int hi) -> Int", ReturnType: "Int", Params: []string{"Int lo", "Int hi"}, Doc: "Draws an `Int` in `[lo, hi)`.", Kind: "method", InsertText: "range(${1:lo}, ${2:hi})"},
		{Name: "ratio", Signature: "r::Random.ratio() -> Float", ReturnType: "Float", Params: nil, Doc: "Draws a `Float` in `[0, 1)`.", Kind: "method", InsertText: "ratio()"},
		{Name: "bits", Signature: "r::Random.bits() -> BitSet", ReturnType: "BitSet", Params: nil, Doc: "Draws a random 64-bit `BitSet`.", Kind: "method", InsertText: "bits()"},
	},
	"Map": {
		{Name: "get", Signature: "Map.get(K key) -> V?", ReturnType: "V?", Params: []string{"K key"}, Doc: "Looks up `key` in the dictionary, returning `V?` (`none` if absent).", Kind: "method", InsertText: "get(${1:key})"},
	},
}

// StdlibModuleMembers lists symbols exposed under `r::`.
var StdlibModuleMembers = map[string][]BuiltinItem{
	"r": {
		{Name: "Clock", Signature: "r::Clock", Doc: "Built-in clock utility (`r::Clock.time()`, `r::Clock.sleep(d)`).", Kind: "type"},
		{Name: "Random", Signature: "r::Random", Doc: "Built-in random generator (`r::Random.new()`, `r::Random.seed(s)`).", Kind: "type"},
	},
}

// BuiltinFunctions lists all Ritchie free functions.
var BuiltinFunctions = map[string]BuiltinItem{
	"print":      {Name: "print", Signature: "print(T value)", Params: []string{"T value"}, Doc: "Writes `value` followed by a newline to stdout. Synchronizes pending service calls in the caller.", Kind: "function", InsertText: "print(${1:value})"},
	"log":        {Name: "log", Signature: "log(T value)", Params: []string{"T value"}, Doc: "Writes `value` followed by a newline to stderr (controlled by `RITCHIE_LOG_LEVEL`).", Kind: "function", InsertText: "log(${1:value})"},
	"range":      {Name: "range", Signature: "range(Int stop) | range(Int start, Int stop, Int step = 1)", Params: []string{"Int start", "Int stop", "Int step = 1"}, Doc: "Iterates over integers in a `for ... in range(...)` loop without allocating an array.", Kind: "function", InsertText: "range(${1:n})"},
	"count":      {Name: "count", Signature: "count(xs) -> Int", ReturnType: "Int", Params: []string{"xs"}, Doc: "Returns the number of elements (array/dict) or UTF-8 bytes (String). Does not wait on future arrays.", Kind: "function", InsertText: "count(${1:xs})"},
	"contains":   {Name: "contains", Signature: "contains(xs, item) -> Bool", ReturnType: "Bool", Params: []string{"xs", "item"}, Doc: "Reports whether an array contains `item` or a string contains substring `item`.", Kind: "function", InsertText: "contains(${1:xs}, ${2:item})"},
	"indexOf":    {Name: "indexOf", Signature: "indexOf(xs, item) -> Int? | (Int, Bool)", Params: []string{"xs", "item"}, Doc: "Finds the index of `item` in an array (`Int?`) or substring in a string (`Int, Bool`).", Kind: "function", InsertText: "indexOf(${1:xs}, ${2:item})"},
	"first":      {Name: "first", Signature: "first(T[] xs) -> T?", Params: []string{"T[] xs"}, Doc: "Returns the first element of `xs`, or `none` if empty.", Kind: "function", InsertText: "first(${1:xs})"},
	"last":       {Name: "last", Signature: "last(T[] xs) -> T?", Params: []string{"T[] xs"}, Doc: "Returns the last element of `xs`, or `none` if empty.", Kind: "function", InsertText: "last(${1:xs})"},
	"append":     {Name: "append", Signature: "append(T[] xs, T value) -> T[]", Params: []string{"T[] xs", "T value"}, Doc: "Returns `xs` with `value` appended (mutates in place when assigned back: `xs = append(xs, v)`).", Kind: "function", InsertText: "append(${1:xs}, ${2:v})"},
	"insert":     {Name: "insert", Signature: "insert(T[] xs, Int i, T value) -> T[]", Params: []string{"T[] xs", "Int i", "T value"}, Doc: "Returns `xs` with `value` inserted at index `i`.", Kind: "function", InsertText: "insert(${1:xs}, ${2:i}, ${3:v})"},
	"removeAt":   {Name: "removeAt", Signature: "removeAt(T[] xs, Int i) -> T[]", Params: []string{"T[] xs", "Int i"}, Doc: "Returns `xs` with the element at index `i` removed.", Kind: "function", InsertText: "removeAt(${1:xs}, ${2:i})"},
	"concat":     {Name: "concat", Signature: "concat(T[] a, T[] b) -> T[]", Params: []string{"T[] a", "T[] b"}, Doc: "Returns the concatenation of arrays `a` and `b`.", Kind: "function", InsertText: "concat(${1:a}, ${2:b})"},
	"reverse":    {Name: "reverse", Signature: "reverse(T[] xs) -> T[]", Params: []string{"T[] xs"}, Doc: "Returns a reversed copy of `xs`.", Kind: "function", InsertText: "reverse(${1:xs})"},
	"sort":       {Name: "sort", Signature: "sort(T[] xs) -> T[]", Params: []string{"T[] xs"}, Doc: "Returns a sorted copy of `xs` (assign back: `xs = sort(xs)`).", Kind: "function", InsertText: "sort(${1:xs})"},
	"fill":       {Name: "fill", Signature: "fill(T value, Int n) -> T[]", Params: []string{"T value", "Int n"}, Doc: "Creates an array of `n` copies of `value`.", Kind: "function", InsertText: "fill(${1:val}, ${2:n})"},
	"isEmpty":    {Name: "isEmpty", Signature: "isEmpty(String s) -> Bool", ReturnType: "Bool", Params: []string{"String s"}, Doc: "Reports whether `s` has length 0.", Kind: "function", InsertText: "isEmpty(${1:s})"},
	"startsWith": {Name: "startsWith", Signature: "startsWith(String s, String prefix) -> Bool", ReturnType: "Bool", Params: []string{"String s", "String prefix"}, Doc: "Reports whether `s` begins with `prefix`.", Kind: "function", InsertText: "startsWith(${1:s}, ${2:prefix})"},
	"endsWith":   {Name: "endsWith", Signature: "endsWith(String s, String suffix) -> Bool", ReturnType: "Bool", Params: []string{"String s", "String suffix"}, Doc: "Reports whether `s` ends with `suffix`.", Kind: "function", InsertText: "endsWith(${1:s}, ${2:suffix})"},
	"toUpper":    {Name: "toUpper", Signature: "toUpper(String s) -> String", ReturnType: "String", Params: []string{"String s"}, Doc: "Returns uppercase copy of `s` (Unicode-aware).", Kind: "function", InsertText: "toUpper(${1:s})"},
	"toLower":    {Name: "toLower", Signature: "toLower(String s) -> String", ReturnType: "String", Params: []string{"String s"}, Doc: "Returns lowercase copy of `s` (Unicode-aware).", Kind: "function", InsertText: "toLower(${1:s})"},
	"trim":       {Name: "trim", Signature: "trim(String s) -> String", ReturnType: "String", Params: []string{"String s"}, Doc: "Trims leading and trailing whitespace from `s`.", Kind: "function", InsertText: "trim(${1:s})"},
	"replace":    {Name: "replace", Signature: "replace(String s, String old, String new) -> String", ReturnType: "String", Params: []string{"String s", "String old", "String new"}, Doc: "Returns a copy of `s` with occurrences of `old` replaced by `new`.", Kind: "function", InsertText: "replace(${1:s}, ${2:old}, ${3:new})"},
	"split":      {Name: "split", Signature: "split(String s, String sep) -> String[]", ReturnType: "String[]", Params: []string{"String s", "String sep"}, Doc: "Splits `s` on `sep`, keeping empty fields. `split(s, \"\")` yields Unicode characters.", Kind: "function", InsertText: "split(${1:s}, ${2:sep})"},
	"join":       {Name: "join", Signature: "join(String[] parts, String sep) -> String", ReturnType: "String", Params: []string{"String[] parts", "String sep"}, Doc: "Joins `parts` separated by `sep`.", Kind: "function", InsertText: "join(${1:parts}, ${2:sep})"},
	"has":        {Name: "has", Signature: "has([K: V] dict, K key) -> Bool", ReturnType: "Bool", Params: []string{"[K: V] dict", "K key"}, Doc: "Reports whether dictionary `dict` contains `key`.", Kind: "function", InsertText: "has(${1:dict}, ${2:key})"},
	"keys":       {Name: "keys", Signature: "keys([K: V] dict) -> K[]", Params: []string{"[K: V] dict"}, Doc: "Returns the keys of `dict` in unspecified order.", Kind: "function", InsertText: "keys(${1:dict})"},
	"values":     {Name: "values", Signature: "values([K: V] dict) -> V[]", Params: []string{"[K: V] dict"}, Doc: "Returns the values of `dict` in unspecified order.", Kind: "function", InsertText: "values(${1:dict})"},
	"remove":     {Name: "remove", Signature: "remove([K: V] dict, K key) -> [K: V]", Params: []string{"[K: V] dict", "K key"}, Doc: "Returns `dict` without `key`.", Kind: "function", InsertText: "remove(${1:dict}, ${2:key})"},
}

// CatalogErrors lists built-in runtime/catalog error types.
var CatalogErrors = map[string]BuiltinItem{
	"DivisionByZero!":        {Name: "DivisionByZero!", Signature: "error DivisionByZero! (catalog)", Doc: "Built-in catalog error: integer division or modulo by zero.", Kind: "error"},
	"OutOfRange!":            {Name: "OutOfRange!", Signature: "error OutOfRange! (catalog)", Doc: "Built-in catalog error: array index or slice out of bounds.", Kind: "error"},
	"MissingKey!":            {Name: "MissingKey!", Signature: "error MissingKey! (catalog)", Doc: "Built-in catalog error: dictionary lookup `d[k]` for an absent key.", Kind: "error"},
	"Malformed!":             {Name: "Malformed!", Signature: "error Malformed! (catalog)", Doc: "Built-in catalog error: invalid parsing, UTF-8 decoding, or HTTP JSON payload.", Kind: "error"},
	"InvalidStringBoundary!": {Name: "InvalidStringBoundary!", Signature: "error InvalidStringBoundary! (catalog)", Doc: "Built-in catalog error: string slice boundary falls inside a multi-byte UTF-8 character.", Kind: "error"},
	"LengthMismatch!":        {Name: "LengthMismatch!", Signature: "error LengthMismatch! (catalog)", Doc: "Built-in catalog error: array length mismatch.", Kind: "error"},
	"Unavailable!":           {Name: "Unavailable!", Signature: "error Unavailable! (catalog)", Doc: "Remote catalog error: service unavailable (call changed nothing).", Kind: "error"},
	"Rejected!":              {Name: "Rejected!", Signature: "error Rejected! (catalog)", Doc: "Remote catalog error: service rejected the call (call changed nothing).", Kind: "error"},
	"Conflict!":              {Name: "Conflict!", Signature: "error Conflict! (catalog)", Doc: "Remote catalog error: conflict (call changed nothing).", Kind: "error"},
	"Unmodified!":            {Name: "Unmodified!", Signature: "error Unmodified! (catalog)", Doc: "Remote catalog error: unmodified (call changed nothing).", Kind: "error"},
	"Cancelled!":             {Name: "Cancelled!", Signature: "error Cancelled! (catalog)", Doc: "Remote catalog error: time budget exhausted or call cancelled.", Kind: "error"},
	"Unverified!":            {Name: "Unverified!", Signature: "error Unverified! (catalog)", Doc: "Remote catalog error: write outcome unknown (may or may not have happened).", Kind: "error"},
}
