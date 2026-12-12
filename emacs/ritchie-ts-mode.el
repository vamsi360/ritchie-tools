;;; ritchie-ts-mode.el --- Tree-sitter major mode and LSP integration for Ritchie -*- lexical-binding: t; -*-

;; Copyright (C) 2026 Vamsi
;; Author: Vamsi
;; Version: 0.1.0
;; Package-Requires: ((emacs "30.1"))
;; Keywords: languages, ritchie, tree-sitter, lsp, eglot
;; URL: https://github.com/vamsi360/ritchie-tools

;;; Commentary:

;; A Tree-sitter major mode for the Ritchie programming language (.ri files)
;; targeting Emacs 30+, with first-class `eglot' and `lsp-mode' integration for
;; `ritchie-ls', `project.el' support for `*.ritchie.toml' projects, and
;; interactive commands to run, compile, serve, and inspect lowered Kernel IR.
;;
;; Quick setup:
;;   (add-to-list 'load-path "/path/to/ritchie/emacs")
;;   (require 'ritchie-ts-mode)
;;   ;; Install grammar once (or run `make install-grammar`):
;;   ;; M-x ritchie-ts-install-grammar
;;   ;; Enable Eglot automatically:
;;   (add-hook 'ritchie-ts-mode-hook #'eglot-ensure)
;;   ;; Or lsp-mode:
;;   ;; (add-hook 'ritchie-ts-mode-hook #'lsp-deferred)

;;; Code:

(require 'treesit)
(require 'prog-mode)
(require 'project)
(require 'compile)

(declare-function treesit-parser-create "treesit.c")
(declare-function treesit-node-type "treesit.c")
(declare-function treesit-node-text "treesit.c")
(declare-function treesit-node-child-by-field-name "treesit.c")
(declare-function treesit-install-language-grammar "treesit")
(declare-function lsp-register-client "lsp-mode")
(declare-function make-lsp-client "lsp-mode")
(declare-function lsp-stdio-connection "lsp-mode")
(declare-function lsp-activate-on "lsp-mode")

;;; Customization

(defgroup ritchie nil
  "Major mode and tooling for the Ritchie programming language."
  :group 'languages
  :prefix "ritchie-")

(defcustom ritchie-ts-mode-indent-offset 2
  "Number of spaces for each indentation step in `ritchie-ts-mode'."
  :type 'integer
  :safe #'integerp
  :group 'ritchie)

(defcustom ritchie-compiler-command "ritchie"
  "Path to the `ritchie' compiler binary."
  :type 'string
  :group 'ritchie)

(defcustom ritchie-compile-command "rcc"
  "Path to the `rcc' command."
  :type 'string
  :group 'ritchie)

(defcustom ritchie-run-command "rcrun"
  "Path to the `rcrun' command."
  :type 'string
  :group 'ritchie)

(defcustom ritchie-ls-command '("ritchie-ls")
  "Command and arguments used to start the Ritchie language server."
  :type '(repeat string)
  :group 'ritchie)

(defcustom ritchie-ls-enable-inlay-hints t
  "When non-nil, enable Ritchie concurrency inlay hints (`send' / `wait')."
  :type 'boolean
  :group 'ritchie)

(defcustom ritchie-ls-debug nil
  "When non-nil, pass `--debug' to Ritchie compiler diagnostics."
  :type 'boolean
  :group 'ritchie)

(defcustom ritchie-serve-port 7824
  "Default localhost port for `ritchie-serve'."
  :type 'integer
  :group 'ritchie)

(defcustom ritchie-grammar-repository "https://github.com/vamsi360/ritchie-tools"
  "Git repository URL containing `tree-sitter-ritchie'."
  :type 'string
  :group 'ritchie)

;;; Grammar source registration

(defvar treesit-language-source-alist)
(with-eval-after-load 'treesit
  (unless (assq 'ritchie treesit-language-source-alist)
    (add-to-list 'treesit-language-source-alist
                 `(ritchie ,ritchie-grammar-repository "main" "tree-sitter-ritchie/src"))))

;;;###autoload
(defun ritchie-ts-install-grammar ()
  "Install the `tree-sitter-ritchie' shared library for Emacs."
  (interactive)
  (let ((treesit-language-source-alist
         (cons `(ritchie ,ritchie-grammar-repository "main" "tree-sitter-ritchie/src")
               (assq-delete-all 'ritchie (copy-alist treesit-language-source-alist)))))
    (treesit-install-language-grammar 'ritchie)))

;;; Syntax table

(defvar ritchie-ts-mode-syntax-table
  (let ((table (make-syntax-table)))
    ;; C-style // and /* ... */ comments
    (modify-syntax-entry ?/ ". 124b" table)
    (modify-syntax-entry ?* ". 23" table)
    (modify-syntax-entry ?\n "> b" table)
    ;; Strings
    (modify-syntax-entry ?\" "\"" table)
    (modify-syntax-entry ?\` "\"" table)
    (modify-syntax-entry ?\\ "\\" table)
    ;; Symbol constituents: keep _ as symbol, @ and ! as symbol constituents
    ;; so `@Catalog' and `Missing!' work naturally with symbol-at-point / xref.
    (modify-syntax-entry ?_ "_" table)
    (modify-syntax-entry ?@ "_" table)
    (modify-syntax-entry ?! "_" table)
    ;; Operators / punctuation
    (modify-syntax-entry ?+ "." table)
    (modify-syntax-entry ?- "." table)
    (modify-syntax-entry ?% "." table)
    (modify-syntax-entry ?< "." table)
    (modify-syntax-entry ?> "." table)
    (modify-syntax-entry ?= "." table)
    (modify-syntax-entry ?| "." table)
    (modify-syntax-entry ?? "." table)
    (modify-syntax-entry ?: "." table)
    table)
  "Syntax table for `ritchie-ts-mode'.")

;;; Font-lock rules (Levels 1-4)

(defvar ritchie-ts-mode--keywords
  '("if" "else" "match" "case" "any" "for" "in"
    "return" "break" "continue" "handle" "resume"
    "and" "or" "not")
  "Ritchie keywords for Tree-sitter font-locking.")

(defvar ritchie-ts-mode--operators
  '("+" "-" "*" "/" "%" "=" "+=" "-=" "*=" "/=" "%="
    "==" "!=" "<" "<=" ">" ">=" "??" "->" "=>" "|" "?" ":" "::")
  "Ritchie operators for Tree-sitter font-locking.")

(defvar ritchie-ts-mode--font-lock-settings
  (treesit-font-lock-rules
   :language 'ritchie
   :feature 'comment
   '((line_comment) @font-lock-comment-face
     (block_comment) @font-lock-comment-face)

   :language 'ritchie
   :feature 'keyword
   `([,@ritchie-ts-mode--keywords] @font-lock-keyword-face
     (self_expression) @font-lock-builtin-face)

   :language 'ritchie
   :feature 'definition
   '((function_declaration name: (identifier) @font-lock-function-name-face)
     (method_declaration name: (identifier) @font-lock-function-name-face)
     (service_method_declaration name: (identifier) @font-lock-function-name-face)
     (service_declaration name: (service_identifier) @font-lock-type-face)
     (struct_declaration name: (type_identifier) @font-lock-type-face)
     (enum_declaration name: (type_identifier) @font-lock-type-face)
     (type_alias_declaration name: (type_identifier) @font-lock-type-face)
     (error_declaration name: (error_identifier) @font-lock-warning-face)
     (constant_declaration name: (constant_identifier) @font-lock-constant-face)
     (enum_member name: (constant_identifier) @font-lock-constant-face))

   :language 'ritchie
   :feature 'type
   '((type_identifier) @font-lock-type-face
     (service_identifier) @font-lock-type-face
     (error_identifier) @font-lock-warning-face)

   :language 'ritchie
   :feature 'string
   '((string_literal) @font-lock-string-face
     (raw_string_literal) @font-lock-string-face
     (f_string_literal) @font-lock-string-face
     (f_string_content) @font-lock-string-face
     (date_literal) @font-lock-string-face
     (time_literal) @font-lock-string-face)

   :language 'ritchie
   :feature 'escape-sequence
   :override t
   '((escape_sequence) @font-lock-escape-face
     (escaped_brace) @font-lock-escape-face)

   :language 'ritchie
   :feature 'constant
   '((boolean_literal) @font-lock-constant-face
     (none_literal) @font-lock-constant-face
     (constant_identifier) @font-lock-constant-face)

   :language 'ritchie
   :feature 'number
   '((integer_literal) @font-lock-number-face
     (float_literal) @font-lock-number-face
     (duration_literal) @font-lock-number-face)

   :language 'ritchie
   :feature 'function
   :override 'keep
   '((call_expression function: (identifier) @font-lock-function-call-face)
     (call_expression
      function: (member_expression
                 property: (identifier) @font-lock-function-call-face)))

   :language 'ritchie
   :feature 'variable
   :override 'keep
   '((parameter name: (identifier) @font-lock-variable-name-face)
     (typed_binding name: (identifier) @font-lock-variable-name-face)
     (variable_declaration name: (identifier) @font-lock-variable-name-face)
     (for_statement variable: (identifier) @font-lock-variable-name-face)
     (for_statement value_variable: (identifier) @font-lock-variable-name-face)
     (handle_arm binding: (identifier) @font-lock-variable-name-face))

   :language 'ritchie
   :feature 'property
   :override 'keep
   '((field_declaration name: (identifier) @font-lock-property-name-face)
     (field_initializer name: (identifier) @font-lock-property-use-face)
     (member_expression property: (identifier) @font-lock-property-use-face)
     (argument name: (identifier) @font-lock-property-use-face)
     (qualified_expression module: (identifier) @font-lock-builtin-face)
     (qualified_type module: (identifier) @font-lock-builtin-face)
     (qualified_error module: (identifier) @font-lock-builtin-face))

   :language 'ritchie
   :feature 'interpolation
   :override t
   '((interpolation "{" @font-lock-misc-punctuation-face
                    "}" @font-lock-misc-punctuation-face)
     (interpolation (identifier) @font-lock-variable-use-face))

   :language 'ritchie
   :feature 'operator
   `([,@ritchie-ts-mode--operators] @font-lock-operator-face)

   :language 'ritchie
   :feature 'bracket
   '((["(" ")" "[" "]" "{" "}"]) @font-lock-bracket-face)

   :language 'ritchie
   :feature 'delimiter
   '((["," "." ";"]) @font-lock-delimiter-face))
  "Tree-sitter font-lock settings for `ritchie-ts-mode'.")

;;; Indentation rules

(defvar ritchie-ts-mode--indent-rules
  `((ritchie
     ((parent-is "source_file") column-0 0)
     ((node-is "}") parent-bol 0)
     ((node-is ")") parent-bol 0)
     ((node-is "]") parent-bol 0)
     ((parent-is "block") parent-bol ritchie-ts-mode-indent-offset)
     ((parent-is "field_declaration_list") parent-bol ritchie-ts-mode-indent-offset)
     ((parent-is "enum_declaration") parent-bol ritchie-ts-mode-indent-offset)
     ((parent-is "match_statement") parent-bol ritchie-ts-mode-indent-offset)
     ((parent-is "handle_clause") parent-bol ritchie-ts-mode-indent-offset)
     ((parent-is "array_literal") parent-bol ritchie-ts-mode-indent-offset)
     ((parent-is "map_literal") parent-bol ritchie-ts-mode-indent-offset)
     ((parent-is "struct_literal") parent-bol ritchie-ts-mode-indent-offset)
     ((parent-is "error_literal") parent-bol ritchie-ts-mode-indent-offset)
     ((parent-is "parameter_list") parent-bol ritchie-ts-mode-indent-offset)
     ((parent-is "argument_list") parent-bol ritchie-ts-mode-indent-offset)
     ((parent-is "block_comment") prev-line 0)
     (no-node parent-bol 0)))
  "Tree-sitter indent rules for `ritchie-ts-mode'.")

;;; Navigation, Imenu, and Defun helpers

(defun ritchie-ts-mode--defun-name (node)
  "Return the human-readable name of declaration NODE."
  (pcase (treesit-node-type node)
    ("service_method_declaration"
     (let ((svc (treesit-node-text (treesit-node-child-by-field-name node "service") t))
           (name (treesit-node-text (treesit-node-child-by-field-name node "name") t)))
       (concat svc "." name)))
    ("method_declaration"
     (let ((recv (treesit-node-text (treesit-node-child-by-field-name node "receiver") t))
           (name (treesit-node-text (treesit-node-child-by-field-name node "name") t)))
       (concat recv "." name)))
    (_
     (when-let* ((name-node (treesit-node-child-by-field-name node "name")))
       (treesit-node-text name-node t)))))

(defvar ritchie-ts-mode--imenu-settings
  '(("Service" "\\`service_declaration\\'" nil nil)
    ("Service Method" "\\`service_method_declaration\\'" nil nil)
    ("Function" "\\`function_declaration\\'" nil nil)
    ("Method" "\\`method_declaration\\'" nil nil)
    ("Error" "\\`error_declaration\\'" nil nil)
    ("Struct" "\\`struct_declaration\\'" nil nil)
    ("Enum" "\\`enum_declaration\\'" nil nil)
    ("Constant" "\\`constant_declaration\\'" nil nil)
    ("Type Alias" "\\`type_alias_declaration\\'" nil nil))
  "Imenu settings for `ritchie-ts-mode'.")

;;; Project root detection (`*.ritchie.toml`) for `project.el' and `eglot'

(defun ritchie-project-root (&optional dir)
  "Locate the nearest ancestor of DIR containing a `*.ritchie.toml' manifest."
  (locate-dominating-file
   (or dir default-directory)
   (lambda (parent)
     (and (file-directory-p parent)
          (= (length (file-expand-wildcards (expand-file-name "*.ritchie.toml" parent))) 1)))))

(defun ritchie-project-try-manifest (dir)
  "Find a Ritchie project root containing `*.ritchie.toml' for DIR."
  (when-let* ((root (ritchie-project-root dir)))
    (cons 'ritchie root)))

(cl-defmethod project-root ((project (head ritchie)))
  "Return the root directory of a Ritchie PROJECT."
  (cdr project))

(add-hook 'project-find-functions #'ritchie-project-try-manifest)

;;; Compilation & Interactive Ritchie Workflow Commands

(defvar ritchie-compilation-error-regexp
  '("^\\([^:\n]+\\.ri\\):\\([0-9]+\\):\\([0-9]+\\):?" 1 2 3)
  "Regexp matching Ritchie compiler error locations.")

(with-eval-after-load 'compile
  (add-to-list 'compilation-error-regexp-alist-alist
               (cons 'ritchie ritchie-compilation-error-regexp))
  (add-to-list 'compilation-error-regexp-alist 'ritchie))

(defun ritchie--target-arg ()
  "Return the project manifest or current buffer file for Ritchie CLI calls."
  (if-let* ((root (ritchie-project-root)))
      (car (file-expand-wildcards (expand-file-name "*.ritchie.toml" root)))
    (or (buffer-file-name)
        (user-error "Buffer is not visiting a .ri file"))))

(defun ritchie-run ()
  "Run the current Ritchie file or project with `rcrun'."
  (interactive)
  (save-some-buffers nil (lambda () (derived-mode-p 'ritchie-ts-mode)))
  (let* ((target (ritchie--target-arg))
         (cmd (format "%s %s%s"
                      (shell-quote-argument ritchie-run-command)
                      (if ritchie-ls-debug "--debug " "")
                      (shell-quote-argument target))))
    (compile cmd)))

(defun ritchie-compile ()
  "Compile the current Ritchie file or project with `rcc'."
  (interactive)
  (save-some-buffers nil (lambda () (derived-mode-p 'ritchie-ts-mode)))
  (let* ((target (ritchie--target-arg))
         (cmd (format "%s %s%s"
                      (shell-quote-argument ritchie-compile-command)
                      (if ritchie-ls-debug "--debug " "")
                      (shell-quote-argument target))))
    (compile cmd)))

(defun ritchie-serve (&optional port)
  "Serve the current Ritchie program's services over HTTP on PORT."
  (interactive
   (list (if current-prefix-arg
             (read-number "Serve port: " ritchie-serve-port)
           ritchie-serve-port)))
  (save-some-buffers nil (lambda () (derived-mode-p 'ritchie-ts-mode)))
  (let* ((port (or port ritchie-serve-port))
         (target (ritchie--target-arg))
         (buf-name "*ritchie-serve*")
         (cmd (format "%s --serve=%d %s%s"
                      (shell-quote-argument ritchie-run-command)
                      port
                      (if ritchie-ls-debug "--debug " "")
                      (shell-quote-argument target))))
    (when (get-buffer-process buf-name)
      (delete-process (get-buffer-process buf-name)))
    (let ((compilation-buffer-name-function (lambda (_) buf-name)))
      (compile cmd t))
    (message "Serving Ritchie services on http://127.0.0.1:%d" port)))

(defun ritchie-show-kernel ()
  "Display the lowered Ritchie Kernel IR (`future<T>`, `send`, `wait`, `join')."
  (interactive)
  (save-some-buffers nil (lambda () (derived-mode-p 'ritchie-ts-mode)))
  (let* ((target (ritchie--target-arg))
         (buf (get-buffer-create "*ritchie-kernel*"))
         (args (append '("kernel" "print")
                       (when ritchie-ls-debug '("--debug"))
                       (list target))))
    (with-current-buffer buf
      (let ((inhibit-read-only t))
        (erase-buffer)
        (let ((exit-code (apply #'call-process ritchie-compiler-command nil buf nil args)))
          (goto-char (point-min))
          (if (zerop exit-code)
              (when (treesit-ready-p 'ritchie t)
                (ritchie-ts-mode))
            (compilation-mode)))
        (view-mode 1)))
    (display-buffer buf '((display-buffer-reuse-window display-buffer-in-side-window)
                          (side . right)
                          (window-width . 0.45)))))

;;; Keymap

(defvar-keymap ritchie-ts-mode-map
  :doc "Keymap for `ritchie-ts-mode'."
  "C-c C-r" #'ritchie-run
  "C-c C-c" #'ritchie-compile
  "C-c C-s" #'ritchie-serve
  "C-c C-k" #'ritchie-show-kernel)

;;; Major Mode Definition

;;;###autoload
(define-derived-mode ritchie-ts-mode prog-mode "Ritchie"
  "Major mode for editing Ritchie source files, powered by Tree-sitter.

\\{ritchie-ts-mode-map}"
  :group 'ritchie
  :syntax-table ritchie-ts-mode-syntax-table

  (setq-local comment-start "// ")
  (setq-local comment-end "")
  (setq-local comment-start-skip "//+\\s-*\\|/\\*+\\s-*")
  (setq-local indent-tabs-mode nil)
  (setq-local tab-width ritchie-ts-mode-indent-offset)

  (when (treesit-ready-p 'ritchie)
    (treesit-parser-create 'ritchie)

    ;; Font-lock
    (setq-local treesit-font-lock-settings ritchie-ts-mode--font-lock-settings)
    (setq-local treesit-font-lock-feature-list
                '((comment definition)
                  (keyword string type)
                  (constant number function variable property escape-sequence)
                  (operator bracket delimiter interpolation)))

    ;; Indentation
    (setq-local treesit-simple-indent-rules ritchie-ts-mode--indent-rules)

    ;; Defun & Imenu navigation
    (setq-local treesit-defun-type-regexp
                (rx bos (or "function_declaration"
                            "method_declaration"
                            "service_method_declaration"
                            "service_declaration"
                            "struct_declaration"
                            "enum_declaration"
                            "error_declaration")
                    eos))
    (setq-local treesit-defun-name-function #'ritchie-ts-mode--defun-name)
    (setq-local treesit-simple-imenu-settings ritchie-ts-mode--imenu-settings)

    ;; Emacs 30 structural navigation
    (setq-local treesit-thing-settings
                `((ritchie
                   (list ,(rx bos (or "block" "parameter_list" "argument_list"
                                      "array_literal" "map_literal"
                                      "field_declaration_list" "struct_literal"
                                      "error_literal")
                              eos))
                   (sentence ,(rx bos (or "variable_declaration" "assignment_statement"
                                          "expression_statement" "if_statement"
                                          "match_statement" "for_statement"
                                          "return_statement" "block_statement")
                                  eos))
                   (text ,(rx bos (or "line_comment" "block_comment"
                                      "string_literal" "raw_string_literal"
                                      "f_string_literal")
                              eos)))))

    (treesit-major-mode-setup)))

;;;###autoload
(add-to-list 'auto-mode-alist '("\\.ri\\'" . ritchie-ts-mode))

;;; LSP Integration: Eglot (built-in Emacs 30+)

(defun ritchie-ls--initialization-options ()
  "Build LSP initializationOptions plist for `ritchie-ls'."
  (list :inlayHints (if ritchie-ls-enable-inlay-hints t :json-false)
        :debug (if ritchie-ls-debug t :json-false)
        :ritchieBin ritchie-compiler-command))

(defun ritchie-eglot-contact (&optional _interactive _project)
  "Return Eglot contact spec for `ritchie-ls'."
  (append ritchie-ls-command
          (list :initializationOptions (ritchie-ls--initialization-options))))

(with-eval-after-load 'eglot
  (defvar eglot-server-programs)
  (add-to-list 'eglot-server-programs
               '(ritchie-ts-mode . ritchie-eglot-contact)))

;;; LSP Integration: lsp-mode

(with-eval-after-load 'lsp-mode
  (defvar lsp-language-id-configuration)
  (add-to-list 'lsp-language-id-configuration '(ritchie-ts-mode . "ritchie"))
  (lsp-register-client
   (make-lsp-client
    :new-connection (lsp-stdio-connection (lambda () ritchie-ls-command))
    :activation-fn (lsp-activate-on "ritchie")
    :major-modes '(ritchie-ts-mode)
    :priority 1
    :server-id 'ritchie-ls
    :initialization-options #'ritchie-ls--initialization-options)))

(provide 'ritchie-ts-mode)
;;; ritchie-ts-mode.el ends here
