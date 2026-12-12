PREFIX ?= $(HOME)/.local
BINDIR ?= $(PREFIX)/bin
EMACS_TS_DIR ?= $(HOME)/.emacs.d/tree-sitter
CC ?= cc

UNAME_S := $(shell uname -s)
ifeq ($(UNAME_S),Darwin)
  LIBEXT := dylib
  SHARED_FLAG := -dynamiclib
else
  LIBEXT := so
  SHARED_FLAG := -shared
endif

GRAMMAR_LIB := libtree-sitter-ritchie.$(LIBEXT)

.PHONY: all build test test-grammar test-ls gen-builtins install install-ls install-grammar clean

all: build

build: build-ls build-grammar

build-ls:
	go -C ritchie-ls build -o bin/ritchie-ls ./cmd/ritchie-ls

build-grammar:
	$(CC) $(SHARED_FLAG) -fPIC -O2 -I tree-sitter-ritchie/src \
		tree-sitter-ritchie/src/parser.c -o tree-sitter-ritchie/$(GRAMMAR_LIB)

test: test-grammar test-ls

test-grammar:
	cd tree-sitter-ritchie && ./node_modules/.bin/tree-sitter test

test-ls:
	go -C ritchie-ls test -v ./...

# Regenerate builtins_gen.go and read-only stub .ri files from a Ritchie compiler checkout:
#   make gen-builtins COMPILER_SRC=/path/to/ritchie
gen-builtins:
	@test -n "$(COMPILER_SRC)" || (echo "Usage: make gen-builtins COMPILER_SRC=/path/to/ritchie" >&2; exit 1)
	go -C ritchie-ls run ./cmd/gen-builtins -src $(COMPILER_SRC)/src/internal/builtin/builtin.go -out internal/analysis

install: install-ls install-grammar

install-ls: build-ls
	mkdir -p $(BINDIR)
	cp ritchie-ls/bin/ritchie-ls $(BINDIR)/ritchie-ls.tmp
	mv -f $(BINDIR)/ritchie-ls.tmp $(BINDIR)/ritchie-ls

install-grammar: build-grammar
	mkdir -p $(EMACS_TS_DIR)
	cp tree-sitter-ritchie/$(GRAMMAR_LIB) $(EMACS_TS_DIR)/$(GRAMMAR_LIB).tmp
	mv -f $(EMACS_TS_DIR)/$(GRAMMAR_LIB).tmp $(EMACS_TS_DIR)/$(GRAMMAR_LIB)
	@echo "Installed $(EMACS_TS_DIR)/$(GRAMMAR_LIB)"

clean:
	rm -rf ritchie-ls/bin tree-sitter-ritchie/$(GRAMMAR_LIB)
