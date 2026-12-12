# Ritchie Editor Tooling (`tree-sitter-ritchie`, `ritchie-ls`, `ritchie-ts-mode`)

<img width="919" height="543" alt="image" src="https://github.com/user-attachments/assets/0ca20332-b98e-4bb8-b936-798c106917c1" />

Tree-sitter grammar, LSP 3.17 language server, and Emacs 30+ major mode (with both **Eglot** and **`lsp-mode`** support) for the [Ritchie](https://ritchie.dev) programming language.

## Repository Layout

| Path | Description |
|---|---|
| `tree-sitter-ritchie/` | Tree-sitter grammar (ABI 14, Emacs 29/30/31 compatible), pre-generated `src/parser.c`, corpus tests, and highlight/indent/locals queries. |
| `ritchie-ls/` | Zero-dependency Go LSP 3.17 language server combining a fault-tolerant Ritchie parser, embedded built-in stubs, and `ritchie kernel print --diagnostics=jsonl`. |
| `emacs/` | `ritchie-ts-mode.el` — Emacs 30+ Tree-sitter major mode, `eglot` & `lsp-mode` registration, `project.el` (`*.ritchie.toml`) root detection, and interactive run/compile/serve/kernel commands. |
| `catalog.ri` | Sample Ritchie program exercising services, error contracts, and async futures. |

## Features

- **Live Compiler Diagnostics (~6 ms)** via `ritchie kernel print --diagnostics=jsonl` over a temporary buffer overlay (works on unsaved buffers and multi-module `*.ritchie.toml` projects).
- **Ritchie Concurrency Inlay Hints & Hover Badges**: parses lowered Kernel IR to annotate async `⚡ send` dispatches and `⏳ wait(...)` synchronization points inline, and shows `future<T>` details on hover.
- **IDE Navigation & Refactoring**: Hover, Go-to-Definition (`M-.`), Go-to-Type-Definition, Find References, Document & Workspace Symbols (`imenu`), Signature Help, and Rename (enforcing Ritchie identifier rules: lowercase locals, `ALL_CAPS` constants, `@Service`, `Error!`).
- **Compiler-Synced Built-in Definitions (`M-.` on `print`, `Decimal`, `r::Clock.sleep`, etc.)**: embeds read-only generated stub files (`builtin.ri`, `r.ri`) extracted directly from the Ritchie compiler's `src/internal/builtin/builtin.go` table and materialized into your OS user cache dir (`ritchie-ls/stubs/`).
- **Context-Aware Completions** on `.`, `:`, `@`, `!` (service methods, `r::Clock` / `r::Random`, cross-module published members only, dictionary `.get()`, error types, built-in free functions).
- **Quick Fixes (`codeAction`)**: `name.unexpected-class`, `contract.undeclared-error`, and value-semantics lint (`sort(xs)` → `xs = sort(xs)`).
- **Semantic Tokens & Canonical Formatting**.

---

## Setup From Scratch (Linux, macOS, Windows)

### Step 1: Install Prerequisites

You need four things on a fresh machine:
1. **Git**
2. **Go 1.27+** (required by both Ritchie and `ritchie-ls`)
3. **A C compiler** (`gcc` or `clang`, to compile `libtree-sitter-ritchie`)
4. **Emacs 30.1+** built with Tree-sitter support
5. **The Ritchie toolchain** (`ritchie`, `rcc`, `rcrun`)

#### Linux (Ubuntu / Debian)

```sh
# 1. C compiler, git, curl, make
sudo apt update && sudo apt install -y build-essential git curl

# 2. Go 1.27+ (if distro package is older than 1.27, install from https://go.dev/dl/)
go version

# 3. Emacs 30+ with Tree-sitter (snap provides latest Emacs 30+/31 with tree-sitter)
sudo snap install emacs --classic

# 4. Ritchie compiler toolchain (installs to ~/.local/bin)
curl -fsSL https://ritchie.dev/install.sh | sh

# Ensure ~/.local/bin is on PATH (add this line to ~/.bashrc or ~/.zshrc)
export PATH="$HOME/.local/bin:$PATH"
```

*(On Fedora: `sudo dnf install gcc make git emacs`; on Arch: `sudo pacman -S base-devel git emacs`.)*

#### macOS

```sh
# 1. Xcode Command Line Tools (provides clang, git, make)
xcode-select --install

# 2. Go 1.27+ and Emacs 30+ (with Tree-sitter)
brew install go
brew install --cask emacs
# (Or: brew tap d12frosted/emacs-plus && brew install emacs-plus@30)

# 3. Ritchie compiler toolchain (installs to ~/.local/bin)
curl -fsSL https://ritchie.dev/install.sh | sh

# Ensure ~/.local/bin is on PATH (add this line to ~/.zshrc)
export PATH="$HOME/.local/bin:$PATH"
```

#### Windows (PowerShell)

```powershell
# 1. Install Git, Go 1.27+, Emacs 30+ (bundles libtree-sitter), and MinGW GCC
winget install Git.Git
winget install GoLang.Go
winget install GNU.Emacs
# GCC via MSYS2 or Scoop (needed to compile libtree-sitter-ritchie.dll):
winget install BrechtSanders.WinLibs.POSIX.UCRT
```

Then install the **Ritchie compiler** for Windows:
1. Download the Windows archive from https://ritchie.dev/downloads/releases/
2. Extract it to a folder such as `%LOCALAPPDATA%\ritchie\bin`
3. Add `%LOCALAPPDATA%\ritchie\bin` and `%USERPROFILE%\.local\bin` to your **User `PATH`** (Settings → Environment Variables) and restart your terminal.

Verify prerequisites on all platforms before continuing:

```sh
go version       # >= 1.27
ritchie --help   # prints ritchie usage
```

---

### Step 2: Build & Install `ritchie-ls` and the Tree-sitter Grammar

#### Linux & macOS

```sh
git clone https://github.com/vamsi360/ritchie-tools.git
cd ritchie-tools
make install
```

`make install` atomically builds and installs:
- `ritchie-ls` → `~/.local/bin/ritchie-ls` (override with `BINDIR=/custom/bin`)
- `libtree-sitter-ritchie.so` (Linux) or `libtree-sitter-ritchie.dylib` (macOS) → `~/.emacs.d/tree-sitter/` (override with `EMACS_TS_DIR=~/.config/emacs/tree-sitter` if your Emacs uses XDG paths)

#### Windows (PowerShell)

```powershell
git clone https://github.com/vamsi360/ritchie-tools.git
cd ritchie-tools

# 1. Build and install ritchie-ls.exe
$binDir = "$env:USERPROFILE\.local\bin"
New-Item -ItemType Directory -Force $binDir | Out-Null
go -C ritchie-ls build -o "$binDir\ritchie-ls.exe" ./cmd/ritchie-ls

# 2. Compile and install libtree-sitter-ritchie.dll for Emacs
$tsDir = "$env:APPDATA\.emacs.d\tree-sitter"
New-Item -ItemType Directory -Force $tsDir | Out-Null
gcc -shared -O2 -I tree-sitter-ritchie/src tree-sitter-ritchie/src/parser.c -o "$tsDir\libtree-sitter-ritchie.dll"
```

#### Alternative: Install Without `make` (All Platforms)

If you prefer not to clone the repo manually:
1. Install `ritchie-ls` directly with Go (puts it in `$(go env GOPATH)/bin`):
   ```sh
   go install github.com/vamsi360/ritchie-tools/ritchie-ls/cmd/ritchie-ls@latest
   ```
2. Configure Emacs using `:vc` below, then run `M-x ritchie-ts-install-grammar` inside Emacs (uses your C compiler to build the grammar from GitHub's pre-generated `src/parser.c` — no Node.js required).

---

### Step 3: Configure Emacs 30+

> **Note:** If your config sets `(setq use-package-always-ensure t)`, keep `:ensure nil` when loading from a local `:load-path`.

#### Option A: Built-in `eglot`

Using a local clone (`/path/to/ritchie-tools/emacs` — e.g. `~/ritchie-tools/emacs` or `C:/Users/<you>/ritchie-tools/emacs`):

```elisp
(use-package ritchie-ts-mode
  :ensure nil
  :load-path "/path/to/ritchie-tools/emacs"
  :mode "\\.ri\\'"
  :init
  (let ((local-bin (expand-file-name "~/.local/bin")))
    (when (file-directory-p local-bin)
      (add-to-list 'exec-path local-bin)))
  :hook ((ritchie-ts-mode . eglot-ensure)
         ;; Optional: inline concurrency hints (⚡ send / ⏳ wait)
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
(defun my/ritchie-mode-setup ()
  "Configure ritchie-ls, concurrency inlay hints, and formatting on save."
  (setq-local tab-width 2
              indent-tabs-mode nil
              lsp-inlay-hint-enable t)
  (add-hook 'before-save-hook #'lsp-format-buffer nil t)
  (lsp-deferred))

(use-package ritchie-ts-mode
  :ensure nil
  :load-path "/path/to/ritchie-tools/emacs"
  :mode "\\.ri\\'"
  :custom
  (ritchie-ts-mode-indent-offset 2)
  (ritchie-ls-enable-inlay-hints t)
  :init
  (let ((local-bin (expand-file-name "~/.local/bin")))
    (when (file-directory-p local-bin)
      (add-to-list 'exec-path local-bin)))
  :hook
  (ritchie-ts-mode . my/ritchie-mode-setup))
```

#### Option C: Minimal Vanilla Emacs (No `use-package`)

```elisp
(add-to-list 'exec-path (expand-file-name "~/.local/bin"))
(add-to-list 'load-path "/path/to/ritchie-tools/emacs")
(require 'ritchie-ts-mode)
(add-hook 'ritchie-ts-mode-hook #'eglot-ensure)
(add-hook 'ritchie-ts-mode-hook #'eglot-inlay-hints-mode)
```

---

### Step 4: Verify Your Setup

1. Verify binaries in your terminal:
   ```sh
   ritchie-ls --version   # e.g. ritchie-ls 0.1.0
   rcrun catalog.ri       # prints total and elapsed time (~50ms)
   ```
2. Verify inside Emacs (`M-:`):
   ```elisp
   (treesit-available-p)                  ;; => t
   (treesit-language-available-p 'ritchie) ;; => t
   (executable-find "ritchie-ls")          ;; => "/.../.local/bin/ritchie-ls"
   ```
3. Open `catalog.ri` in Emacs and try:
   - Syntax highlighting & `TAB` indentation
   - Inline concurrency hints (`⚡ send` on `@Catalog.price(...)` and `⏳ wait(tea, scone, cake)` on `print(...)`)
   - Hover on `tea` (shows `Decimal tea` + `future<Decimal>`)
   - `M-.` on `@Catalog.price`, `print`, `Decimal`, `has`, or `r::Clock.sleep` (jumps to user code or read-only generated stubs)
   - `C-c C-k` to view the lowered Kernel IR side-by-side
   - `C-c C-r` to run the program

---

## Keybindings in `ritchie-ts-mode`

| Key | Command | Action |
|---|---|---|
| `C-c C-r` | `ritchie-run` | Run current file or `*.ritchie.toml` project with `rcrun` |
| `C-c C-c` | `ritchie-compile` | Compile with `rcc` |
| `C-c C-s` | `ritchie-serve` | Serve HTTP service endpoints (`rcrun --serve=7824`, `C-u` for custom port) |
| `C-c C-k` | `ritchie-show-kernel` | Show lowered Kernel IR (`future<T>`, `send`, `wait`, `join`) in a side window |

## Customization Options

```elisp
(setq ritchie-ts-mode-indent-offset 2       ; default: 2
      ritchie-ls-enable-inlay-hints t       ; default: t
      ritchie-ls-debug nil                  ; pass --debug to ritchie compiler checks
      ritchie-serve-port 7824               ; default HTTP port for ritchie-serve
      ritchie-compiler-command "ritchie"    ; override if ritchie is in a custom path
      ritchie-ls-command '("ritchie-ls"))   ; override if ritchie-ls is in a custom path
```

## Troubleshooting

- **GUI Emacs (macOS / Linux) can't find `ritchie` or `ritchie-ls`**: GUI sessions often don't inherit shell `PATH`. Install `exec-path-from-shell` or add `~/.local/bin` to both `exec-path` and `(setenv "PATH" ...)`.
- **`(treesit-language-available-p 'ritchie)` returns `nil`**: Check that `libtree-sitter-ritchie.{so,dylib,dll}` is in `(expand-file-name "tree-sitter" user-emacs-directory)` (which may be `~/.config/emacs/tree-sitter` on Linux or `%APPDATA%\.emacs.d\tree-sitter` on Windows), or add its folder to `treesit-extra-load-path`.
- **Inlay hints don't appear**: Enable `eglot-inlay-hints-mode` (Eglot) or set `(setq-local lsp-inlay-hint-enable t)` before `(lsp-deferred)` (`lsp-mode`).
- **Upgrading `ritchie-ls` while Emacs is running**: `make install-ls` replaces the binary atomically; run `M-x lsp-workspace-restart` or `M-x eglot-reconnect` to switch live buffers to the new binary.
- **Where built-in stubs live**: `ritchie-ls` materializes read-only `builtin.ri` and `r.ri` into:
  - Linux: `~/.cache/ritchie-ls/stubs/`
  - macOS: `~/Library/Caches/ritchie-ls/stubs/`
  - Windows: `%LOCALAPPDATA%\ritchie-ls\stubs\`

## Development & Testing

```sh
make build                                        # build ritchie-ls and libtree-sitter-ritchie
make test                                         # run tree-sitter corpus tests + Go LSP end-to-end tests
make gen-builtins COMPILER_SRC=/path/to/ritchie   # regenerate builtins & stub .ri files from compiler source
```

If you modify `tree-sitter-ritchie/grammar.js`, regenerate `src/parser.c` (requires Node.js 18+):

```sh
cd tree-sitter-ritchie
npm install
./node_modules/.bin/tree-sitter generate --abi 14
./node_modules/.bin/tree-sitter test
```

To run the Emacs ERT tests in batch mode:

```sh
emacs --batch -L emacs -l ert -l emacs/test/ritchie-ts-mode-test.el -f ert-run-tests-batch-and-exit
```
