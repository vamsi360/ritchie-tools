/// <reference types="tree-sitter-cli/dsl" />
// @ts-check

const PREC = {
  CLOSURE: 1,
  TERNARY: 2,
  OR: 3,
  AND: 4,
  NOT: 5,
  EQUALITY: 6,
  COMPARE: 7,
  COALESCE: 8,
  ADD: 9,
  MUL: 10,
  UNARY: 11,
  POSTFIX: 12,
  CALL: 13,
  MEMBER: 14,
  QUALIFIED: 15,
};

module.exports = grammar({
  name: 'ritchie',

  extras: $ => [
    /\s/,
    $.line_comment,
    $.block_comment,
  ],

  word: $ => $.identifier,

  conflicts: $ => [
    [$.qualified_type, $.qualified_expression],
    [$.qualified_error, $.qualified_expression],
    [$.closure_parameters, $._primary_expression],
    [$._type, $._primary_expression],
  ],

  rules: {
    source_file: $ => repeat($._top_level_item),

    _top_level_item: $ => choice(
      $.error_declaration,
      $.service_declaration,
      $.service_method_declaration,
      $.struct_declaration,
      $.enum_declaration,
      $.method_declaration,
      $.function_declaration,
      $.type_alias_declaration,
      $.constant_declaration,
    ),

    // ------------------------------------------------------------------
    // Comments
    // ------------------------------------------------------------------
    line_comment: _ => token(seq('//', /[^\n]*/)),

    block_comment: _ => token(seq(
      '/*',
      /[^*]*\*+([^/*][^*]*\*+)*/,
      '/',
    )),

    // ------------------------------------------------------------------
    // Top-level Declarations
    // ------------------------------------------------------------------

    // Missing! { String item }  |  High! {}  |  Low!
    error_declaration: $ => seq(
      field('name', $.error_identifier),
      optional(field('body', $.field_declaration_list)),
    ),

    // @Catalog {}
    service_declaration: $ => seq(
      field('name', $.service_identifier),
      '{',
      '}',
    ),

    // @Catalog.price(String item) -> Decimal | Missing! { ... }
    service_method_declaration: $ => seq(
      field('service', $.service_identifier),
      '.',
      field('name', $.identifier),
      field('parameters', $.parameter_list),
      optional(field('return_type', $.return_clause)),
      field('body', $.block),
    ),

    // Point { Int x \n Int y = 0 }
    struct_declaration: $ => seq(
      field('name', $.type_identifier),
      field('body', $.field_declaration_list),
    ),

    field_declaration_list: $ => seq(
      '{',
      repeat(seq($.field_declaration, optional(choice(',', ';')))),
      '}',
    ),

    field_declaration: $ => seq(
      field('type', $._type),
      field('name', $.identifier),
      optional(seq('=', field('default', $._expression))),
    ),

    // Figure { CIRCLE, SQUARE }
    enum_declaration: $ => seq(
      field('name', $.type_identifier),
      '{',
      commaSep1($.enum_member),
      optional(','),
      '}',
    ),

    enum_member: $ => seq(
      field('name', $.constant_identifier),
      optional(seq('=', field('value', $._expression))),
    ),

    // Point.shift(Int dx) { ... }
    method_declaration: $ => seq(
      field('receiver', $.type_identifier),
      '.',
      field('name', $.identifier),
      field('parameters', $.parameter_list),
      optional(field('return_type', $.return_clause)),
      field('body', $.block),
    ),

    // main() { ... } | greet(String name, String greeting = "hello") -> String { ... }
    function_declaration: $ => seq(
      field('name', $.identifier),
      field('parameters', $.parameter_list),
      optional(field('return_type', $.return_clause)),
      field('body', $.block),
    ),

    parameter_list: $ => seq(
      '(',
      commaSep($.parameter),
      ')',
    ),

    parameter: $ => seq(
      field('type', $._type),
      field('name', $.identifier),
      optional(seq('=', field('default', $._expression))),
    ),

    return_clause: $ => seq(
      '->',
      field('type', choice($.tuple_type, $._type, $.none_literal)),
      repeat(seq('|', field('error', $._error_type))),
    ),

    _error_type: $ => choice(
      $.error_identifier,
      $.qualified_error,
    ),

    qualified_error: $ => prec(PREC.QUALIFIED, seq(
      field('module', $.identifier),
      '::',
      field('name', $.error_identifier),
    )),

    // Step = (Int) -> Int
    type_alias_declaration: $ => seq(
      field('name', $.type_identifier),
      '=',
      field('type', $._type),
    ),

    // Int LIMIT = 42  |  [String: Int] RANK = ...
    constant_declaration: $ => seq(
      field('type', $._type),
      field('name', $.constant_identifier),
      '=',
      field('value', $._expression),
    ),

    // ------------------------------------------------------------------
    // Types
    // ------------------------------------------------------------------
    _type: $ => choice(
      $.type_identifier,
      $.qualified_type,
      $.array_type,
      $.map_type,
      $.nullable_type,
      $.function_type,
    ),

    qualified_type: $ => prec(PREC.QUALIFIED, seq(
      field('module', $.identifier),
      '::',
      field('name', $.type_identifier),
    )),

    array_type: $ => prec.left(1, seq(
      field('element', $._type),
      '[',
      optional(field('size', $.integer_literal)),
      ']',
    )),

    map_type: $ => seq(
      '[',
      field('key', $._type),
      ':',
      field('value', $._type),
      ']',
    ),

    nullable_type: $ => prec.left(1, seq(
      field('inner', $._type),
      '?',
    )),

    function_type: $ => seq(
      '(',
      commaSep($._type),
      ')',
      '->',
      field('return_type', choice($.tuple_type, $._type, $.none_literal)),
    ),

    tuple_type: $ => seq(
      '(',
      $._type,
      repeat1(seq(',', $._type)),
      ')',
    ),

    // ------------------------------------------------------------------
    // Statements
    // ------------------------------------------------------------------
    block: $ => seq(
      '{',
      optional(seq(
        $._statement,
        repeat(seq($._terminator, $._statement)),
        optional($._terminator),
      )),
      '}',
    ),

    _terminator: _ => choice('\n', ';'),

    _statement: $ => choice(
      $.variable_declaration,
      $.assignment_statement,
      $.if_statement,
      $.match_statement,
      $.for_statement,
      $.return_statement,
      $.break_statement,
      $.continue_statement,
      $.resume_statement,
      $.block_statement,
      $.expression_statement,
    ),

    block_statement: $ => seq(
      $.block,
      optional($.handle_clause),
    ),

    // Supports:
    //   Decimal tea, scone, cake
    //   Int left, right = 1, 2
    //   Int n, Bool ok = pair()
    //   Int a = check(-2) handle Low! e => e.n * 10
    variable_declaration: $ => prec.dynamic(2, seq(
      $.typed_binding,
      repeat(seq(',', choice($.typed_binding, field('name', $.identifier)))),
      optional(seq(
        '=',
        commaSep1(field('value', $._expression)),
        optional($.handle_clause),
      )),
    )),

    typed_binding: $ => seq(
      field('type', $._type),
      field('name', $.identifier),
    ),

    assignment_statement: $ => seq(
      field('left', $._expression),
      field('operator', choice('=', '+=', '-=', '*=', '/=', '%=')),
      field('right', $._expression),
      optional($.handle_clause),
    ),

    expression_statement: $ => seq(
      $._expression,
      optional($.handle_clause),
    ),

    if_statement: $ => seq(
      'if',
      field('condition', $._expression),
      field('consequence', $.block),
      optional(seq(
        'else',
        field('alternative', choice($.if_statement, $.block)),
      )),
    ),

    match_statement: $ => seq(
      'match',
      optional(field('subject', $._expression)),
      '{',
      repeat($.match_arm),
      '}',
    ),

    match_arm: $ => choice(
      seq(
        'case',
        field('pattern', $._expression),
        '=>',
        field('body', $.block),
      ),
      seq(
        'any',
        '=>',
        field('body', $.block),
      ),
    ),

    for_statement: $ => seq(
      optional(seq(field('label', $.identifier), ':')),
      'for',
      optional(choice(
        seq(
          field('variable', $.identifier),
          optional(seq(',', field('value_variable', $.identifier))),
          'in',
          field('iterable', $._expression),
        ),
        field('condition', $._expression),
      )),
      field('body', $.block),
      optional($.handle_clause),
    ),

    return_statement: $ => prec.right(seq(
      'return',
      optional(commaSep1($._expression)),
    )),

    break_statement: $ => prec.right(seq(
      'break',
      optional(field('label', $.identifier)),
    )),

    continue_statement: $ => prec.right(seq(
      'continue',
      optional(field('label', $.identifier)),
    )),

    resume_statement: $ => seq(
      'resume',
      $._expression,
    ),

    // handle Missing! => 0.00
    // handle Low! e => e.n * 10
    // handle { Low! => continue  High! => break }
    handle_clause: $ => seq(
      'handle',
      choice(
        $.handle_arm,
        seq('{', repeat($.handle_arm), '}'),
      ),
    ),

    handle_arm: $ => seq(
      field('error', $._error_type),
      optional(field('binding', $.identifier)),
      '=>',
      field('body', choice(
        $.block,
        $.return_statement,
        $.break_statement,
        $.continue_statement,
        $._expression,
      )),
    ),

    // ------------------------------------------------------------------
    // Expressions
    // ------------------------------------------------------------------
    _expression: $ => choice(
      $.closure_expression,
      $.ternary_expression,
      $.binary_expression,
      $.unary_expression,
      $.call_expression,
      $.index_expression,
      $.slice_expression,
      $.member_expression,
      $.struct_literal,
      $.error_literal,
      $._primary_expression,
    ),

    closure_expression: $ => prec.right(PREC.CLOSURE, seq(
      field('parameters', choice($.identifier, $.closure_parameters)),
      '=>',
      field('body', $._expression),
    )),

    closure_parameters: $ => seq(
      '(',
      commaSep($.identifier),
      ')',
    ),

    ternary_expression: $ => prec.right(PREC.TERNARY, seq(
      field('condition', $._expression),
      '?',
      field('consequence', $._expression),
      ':',
      field('alternative', $._expression),
    )),

    binary_expression: $ => choice(
      prec.left(PREC.OR, seq(field('left', $._expression), field('operator', 'or'), field('right', $._expression))),
      prec.left(PREC.AND, seq(field('left', $._expression), field('operator', 'and'), field('right', $._expression))),
      prec.left(PREC.EQUALITY, seq(field('left', $._expression), field('operator', choice('==', '!=')), field('right', $._expression))),
      prec.left(PREC.COMPARE, seq(field('left', $._expression), field('operator', choice('<', '<=', '>', '>=')), field('right', $._expression))),
      prec.left(PREC.COALESCE, seq(field('left', $._expression), field('operator', '??'), field('right', $._expression))),
      prec.left(PREC.ADD, seq(field('left', $._expression), field('operator', choice('+', '-')), field('right', $._expression))),
      prec.left(PREC.MUL, seq(field('left', $._expression), field('operator', choice('*', '/', '%')), field('right', $._expression))),
    ),

    unary_expression: $ => choice(
      prec(PREC.NOT, seq(field('operator', 'not'), field('operand', $._expression))),
      prec(PREC.UNARY, seq(field('operator', '-'), field('operand', $._expression))),
    ),

    call_expression: $ => prec(PREC.CALL, seq(
      field('function', $._expression),
      field('arguments', $.argument_list),
    )),

    argument_list: $ => seq(
      '(',
      commaSep($.argument),
      ')',
    ),

    argument: $ => choice(
      seq(field('name', $.identifier), ':', field('value', $._expression)),
      $._expression,
    ),

    index_expression: $ => prec(PREC.POSTFIX, seq(
      field('object', $._expression),
      '[',
      field('index', $._expression),
      ']',
    )),

    slice_expression: $ => prec(PREC.POSTFIX, seq(
      field('object', $._expression),
      '[',
      optional(field('start', $._expression)),
      ':',
      optional(field('end', $._expression)),
      ']',
    )),

    member_expression: $ => prec.left(PREC.MEMBER, seq(
      field('object', $._expression),
      '.',
      field('property', choice($.identifier, $.constant_identifier)),
    )),

    struct_literal: $ => prec(PREC.POSTFIX, seq(
      field('type', choice($.type_identifier, $.qualified_type)),
      '{',
      commaSep($.field_initializer),
      optional(','),
      '}',
    )),

    error_literal: $ => prec(PREC.POSTFIX, seq(
      field('type', choice($.error_identifier, $.qualified_error)),
      '{',
      commaSep($.field_initializer),
      optional(','),
      '}',
    )),

    field_initializer: $ => seq(
      field('name', $.identifier),
      ':',
      field('value', $._expression),
    ),

    _primary_expression: $ => choice(
      $.identifier,
      $.constant_identifier,
      $.type_identifier,
      $.service_identifier,
      $.error_identifier,
      $.qualified_expression,
      $.self_expression,
      $.duration_literal,
      $.date_literal,
      $.time_literal,
      $.float_literal,
      $.integer_literal,
      $.boolean_literal,
      $.none_literal,
      $.f_string_literal,
      $.string_literal,
      $.raw_string_literal,
      $.array_literal,
      $.map_literal,
      $.parenthesized_expression,
    ),

    qualified_expression: $ => prec(PREC.QUALIFIED, seq(
      field('module', $.identifier),
      '::',
      field('name', choice(
        $.type_identifier,
        $.service_identifier,
        $.error_identifier,
        $.identifier,
        $.constant_identifier,
      )),
    )),

    self_expression: _ => 'self',

    parenthesized_expression: $ => seq('(', $._expression, ')'),

    array_literal: $ => seq(
      '[',
      commaSep($._expression),
      optional(','),
      ']',
    ),

    map_literal: $ => choice(
      seq('[', ':', ']'),
      seq('[', commaSep1($.map_entry), optional(','), ']'),
    ),

    map_entry: $ => seq(
      field('key', $._expression),
      ':',
      field('value', $._expression),
    ),

    // ------------------------------------------------------------------
    // Strings & F-Strings
    // ------------------------------------------------------------------
    f_string_literal: $ => seq(
      'f"',
      repeat(choice(
        $.f_string_content,
        $.escape_sequence,
        $.escaped_brace,
        $.interpolation,
      )),
      '"',
    ),

    f_string_content: _ => token.immediate(prec(1, /[^"\\{}]+/)),

    escaped_brace: _ => token.immediate(choice('{{', '}}')),

    interpolation: $ => seq(
      '{',
      $._expression,
      '}',
    ),

    string_literal: $ => seq(
      '"',
      repeat(choice(
        $.string_content,
        $.escape_sequence,
      )),
      '"',
    ),

    string_content: _ => token.immediate(prec(1, /[^"\\]+/)),

    escape_sequence: _ => token.immediate(seq(
      '\\',
      choice(/[nrt"\\0]/, /x[0-9a-fA-F]{2}/, /u[0-9a-fA-F]{4}/),
    )),

    raw_string_literal: _ => token(seq('`', /[^`]*/, '`')),

    // ------------------------------------------------------------------
    // Literals & Identifiers
    // ------------------------------------------------------------------
    duration_literal: _ => token(prec(3, /[0-9]+(ns|us|ms|s|m|h|d)/)),
    date_literal: _ => token(prec(3, /d[0-9]{4}-[0-9]{2}-[0-9]{2}/)),
    time_literal: _ => token(prec(3, /t[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?/)),
    float_literal: _ => token(prec(2, /[0-9]+\.[0-9]+([eE][+-]?[0-9]+)?/)),
    integer_literal: _ => token(prec(1, /0x[0-9a-fA-F]+|[0-9]+/)),
    boolean_literal: _ => choice('true', 'false'),
    none_literal: _ => 'none',

    service_identifier: _ => token(prec(2, /@[A-Z][A-Za-z0-9_]*/)),
    error_identifier: _ => token(prec(2, /[A-Z][A-Za-z0-9_]*!/)),
    constant_identifier: _ => token(prec(2, /[A-Z][A-Z0-9_]+/)),
    type_identifier: _ => token(prec(1, /[A-Z]([A-Za-z0-9_]*[a-z][A-Za-z0-9_]*)?/)),
    identifier: _ => /[a-z_][A-Za-z0-9_]*/,
  },
});

/**
 * @param {RuleOrLiteral} rule
 */
function commaSep(rule) {
  return optional(commaSep1(rule));
}

/**
 * @param {RuleOrLiteral} rule
 */
function commaSep1(rule) {
  return seq(rule, repeat(seq(',', rule)));
}
