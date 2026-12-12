# Ritchie Editor Tooling (`tree-sitter-ritchie`, `ritchie-ls`, `ritchie-ts-mode`)

<img width="919" height="543" alt="image" src="https://github.com/user-attachments/assets/0ca20332-b98e-4bb8-b936-798c106917c1" />


Tree-sitter grammar, LSP 3.17 language server, and Emacs 30+ major mode (with both **Eglot** and **`lsp-mode`** support) for the [Ritchie](https://ritchie.dev) programming language.

## Repository Layout

| Path | Description |
|---|---|
| `tree-sitter-ritchie/` | Tree-sitter grammar (ABI 14, Emacs 30 compatible), pre-generated `src/parser.c`, corpus tests, and highlight/indent/locals queries. |
| `ritchie-ls/` | Zero-dependency Go LSP 3.17 language server combining a fault-tolerant Ritchie parser with `ritchie kernel print --diagnostics=jsonl`. |
| `emacs/` | `ritchie-ts-mode.el` — Emacs 30+ Tree-sitter major mode, `eglot` & `lsp-mode` registration, `project.el` (`*.ritchie.toml`) root detection, and interactive run/compile/serve/kernel commands. |
| `catalog.ri` | Sample Ritchie program exercising services, error contracts, and async futures. |

## Features

- **Live Compiler Diagnostics (~6 ms)** via `ritchie kernel print --diagnostics=jsonl` over a temporary buffer overlay (works on unsaved buffers and multi-module `*.ritchie.toml` projects).
- **Ritchie Concurrency Inlay Hints & Hover Badges**: parses lowered Kernel IR to annotate async `⚡ send` dispatches and `⏳ wait(...)` synchronization points inline, and shows `future<T>` details on hover.
- **IDE Navigation & Refactoring**: Hover, Go-to-Definition (`M-.`), Go-to-Type-Definition, Find References, Document & Workspace Symbols (`imenu`), Signature Help, and Rename (enforcing Ritchie identifier rules: lowercase locals, `ALL_CAPS` constants, `@Service`, `Error!`).
- **Compiler-Synced Built-in Definitions (`M-.` on `print`, `Decimal`, `r::Clock.sleep`, etc.)**: embeds read-only generated stub files (`builtin.ri`, `r.ri`) extracted directly from the Ritchie compiler's `src/internal/builtin/builtin.go` table and materialized into `~/.cache/ritchie-ls/stubs/`.
- **Context-Aware Completions** on `.`, `:`, `@`, `!` (service methods, `r::Clock` / `r::Random`, cross-module published members only, dictionary `.get()`, error types, built-in free functions).
- **Quick Fixes (`codeAction`)**: `name.unexpected-class`, `contract.undeclared-error`, and value-semantics lint (`sort(xs)` → `xs = sort(xs)`).
- **Semantic Tokens & Canonical Formatting**.

---

## Installation

### Prerequisites

- **Emacs 30.1+** built with Tree-sitter support (`(treesit-available-p)` returns `t`)
- **Ritchie toolchain** (`ritchie`, `rcc`, `rcrun`) on `PATH` — see [ritchie.dev](https://ritchie.dev)
- **Go 1.27+** (to build `ritchie-ls`)
- **C compiler** (`cc` / `gcc` / `clang`) to compile `libtree-sitter-ritchie`

### 1. Clone and Install Binary + Grammar

```sh
git clone https://github.com/vamsi360/ritchie-tools.git
cd ritchie-tools
make install
```

`make install` does two things:
1. Builds and installs `ritchie-ls` to `~/.local/bin/ritchie-ls` (override with `BINDIR=...`). Make sure `~/.local/bin` is on your `PATH` (and Emacs `exec-path`).
2. Compiles and installs `libtree-sitter-ritchie.so` (or `.dylib` on macOS) into `~/.emacs.d/tree-sitter/` (override with `EMACS_TS_DIR=...`).

> **Alternative (no local clone needed for the binary/grammar):**
> - Install the language server directly via Go:
>   ```sh
>   go install github.com/vamsi360/ritchie-tools/ritchie-ls/cmd/ritchie-ls@latest
>   ```
> - Install the Tree-sitter grammar directly from Emacs after loading `ritchie-ts-mode`:
>   ```
>   M-x ritchie-ts-install-grammar
>   ```

### 2. Configure Emacs 30+

#### Option A: Built-in Eglot (recommended)

```elisp
;; Using a local clone:
(use-package ritchie-ts-mode
  :load-path "/path/to/ritchie-tools/emacs"
  :mode "\\.ri\\'"
  :hook ((ritchie-ts-mode . eglot-ensure)
         ;; Optional: show Ritchie concurrency inlay hints (⚡ send / ⏳ wait)
         (ritchie-ts-mode . eglot-inlay-hints-mode)))
```

Or install directly from GitHub with Emacs 30's built-in `:vc`:

```elisp
(use-package ritchie-ts-mode
  :vc (:url "https://github.com/vamsi360/ritchie-tools"
       :rev :newest
       :lisp-dir "emacs")
  :mode "\\.ri\\'"
  :hook ((ritchie-ts-mode . eglot-ensure)
         (ritchie-ts-mode . eglot-inlay-hints-mode)))
```

#### Option B: `lsp-mode`

```elisp
(use-package ritchie-ts-mode
  :load-path "/path/to/ritchie-tools/emacs"
  :mode "\\.ri\\'"
  :hook ((ritchie-ts-mode . lsp-deferred)
         ;; Optional: show Ritchie concurrency inlay hints
         (ritchie-ts-mode . lsp-inlay-hints-mode)))
```

### 3. Verify Your Setup

1. Check the language server binary is reachable:
   ```sh
   ritchie-ls --version
   ```
2. In Emacs, verify the Tree-sitter grammar is loaded:
   ```elisp
   M-: (treesit-language-available-p 'ritchie)  ;; => t
   ```
3. Open `catalog.ri` — `ritchie-ts-mode` activates automatically, starts `ritchie-ls`, highlights the buffer, and shows concurrency hints (`⚡ send` / `⏳ wait`).

---

## Keybindings in `ritchie-ts-mode`

| Key | Command | Action |
|---|---|---|
| `C-c C-r` | `ritchie-run` | Run current file or `*.ritchie.toml` project with `rcrun` |
| `C-c C-c` | `ritchie-compile` | Compile with `rcc` |
| `C-c C-s` | `ritchie-serve` | Serve HTTP service endpoints (`rcrun --serve=7824`, prefix arg for custom port) |
| `C-c C-k` | `ritchie-show-kernel` | Show lowered Kernel IR (`future<T>`, `send`, `wait`, `join`) in a side window |

## Customization Options

```elisp
(setq ritchie-ts-mode-indent-offset 2       ; default: 2
      ritchie-ls-enable-inlay-hints t       ; default: t
      ritchie-ls-debug nil                  ; pass --debug to ritchie compiler checks
      ritchie-serve-port 7824)              ; default HTTP port for ritchie-serve
```

## Development & Testing

```sh
make build                                        # build ritchie-ls and libtree-sitter-ritchie
make test                                         # run tree-sitter corpus tests + Go LSP end-to-end tests
make gen-builtins COMPILER_SRC=/path/to/ritchie   # regenerate builtins & stub .ri files from compiler source
```
