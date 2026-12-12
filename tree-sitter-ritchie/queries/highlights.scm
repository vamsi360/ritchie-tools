; Comments
(line_comment) @comment
(block_comment) @comment

; Keywords
[
  "if"
  "else"
  "match"
  "case"
  "any"
  "for"
  "in"
  "return"
  "break"
  "continue"
  "handle"
  "resume"
] @keyword

[
  "and"
  "or"
  "not"
] @keyword.operator

; Builtin / special
(self_expression) @variable.builtin
(boolean_literal) @constant.builtin
(none_literal) @constant.builtin

; Types, Services, Errors, Constants
(type_identifier) @type
(service_identifier) @type.service
(error_identifier) @type.error
(constant_identifier) @constant

; Modules
(qualified_type module: (identifier) @module)
(qualified_expression module: (identifier) @module)
(qualified_error module: (identifier) @module)

; Declarations
(function_declaration name: (identifier) @function)
(method_declaration name: (identifier) @function.method)
(service_method_declaration name: (identifier) @function.method)
(parameter name: (identifier) @variable.parameter)
(field_declaration name: (identifier) @property)
(field_initializer name: (identifier) @property)
(enum_member name: (constant_identifier) @constant)

; Calls & Members
(call_expression
  function: (identifier) @function.call)
(call_expression
  function: (member_expression
    property: (identifier) @function.method.call))
(member_expression
  property: (identifier) @property)
(argument name: (identifier) @variable.parameter)

; Literals
(string_literal) @string
(raw_string_literal) @string
(f_string_literal) @string
(escape_sequence) @string.escape
(escaped_brace) @string.escape
(integer_literal) @number
(float_literal) @number.float
(duration_literal) @number
(date_literal) @string.special
(time_literal) @string.special

; Interpolation punctuation
(interpolation "{" @punctuation.special "}" @punctuation.special)

; Operators
[
  "+"
  "-"
  "*"
  "/"
  "%"
  "="
  "+="
  "-="
  "*="
  "/="
  "%="
  "=="
  "!="
  "<"
  "<="
  ">"
  ">="
  "??"
  "->"
  "=>"
  "|"
  "?"
  ":"
  "::"
] @operator

; Punctuation
["(" ")" "[" "]" "{" "}"] @punctuation.bracket
["," "." ";"] @punctuation.delimiter
