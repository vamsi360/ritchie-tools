(function_declaration) @local.scope
(method_declaration) @local.scope
(service_method_declaration) @local.scope
(block) @local.scope
(for_statement) @local.scope

(parameter name: (identifier) @local.definition)
(variable_declaration name: (identifier) @local.definition)
(typed_binding name: (identifier) @local.definition)
(for_statement variable: (identifier) @local.definition)
(for_statement value_variable: (identifier) @local.definition)
(handle_arm binding: (identifier) @local.definition)

(identifier) @local.reference
