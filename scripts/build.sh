#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT_DIR}"

echo "=== Building Nodus ==="

# 1. Build frontend strictly if web/package.json exists
if [ -f "web/package.json" ]; then
    echo "--- Building Frontend (SvelteKit) ---"
    (
        cd web
        if [ ! -f "package-lock.json" ]; then
            echo "Error: package-lock.json is required for strict build" >&2
            exit 1
        fi
        npm ci
        npm run check
        npm run test:unit
        npm run build
    )

    if [ ! -f "web/build/200.html" ]; then
        echo "Error: web/build/200.html is missing after build" >&2
        exit 1
    fi

    echo "Copying web/build assets to internal/web/assets..."
    mkdir -p internal/web/assets
    # Clean old assets completely to prevent stale hashes and leftover artifacts
    rm -rf internal/web/assets/*
    cp -R web/build/* internal/web/assets/
else
    echo "Notice: web/package.json not found; using embedded assets."
fi

# 2. Verify Go formatting (strict check, no silent rewrite)
echo "--- Verifying gofmt ---"
UNFORMATTED=$(gofmt -l cmd internal)
if [ -n "${UNFORMATTED}" ]; then
    echo "Error: The following Go files are not formatted properly according to gofmt:" >&2
    echo "${UNFORMATTED}" >&2
    echo "Run 'gofmt -w <file>' to fix formatting issues before building." >&2
    exit 1
fi

# 3. Verify sqlc generation reproducibility
SQLC_FILES=("clusters.sql.go" "db.go" "models.go")
if command -v sqlc >/dev/null 2>&1; then
    echo "--- Verifying sqlc code generation ---"
    for f in "${SQLC_FILES[@]}"; do
        if [ ! -f "internal/storage/${f}" ]; then
            echo "Error: expected pre-existing generated file internal/storage/${f} is missing" >&2
            exit 1
        fi
    done

    TEMP_SQLC=$(mktemp -d)
    trap 'rm -rf "${TEMP_SQLC}"' EXIT

    for f in "${SQLC_FILES[@]}"; do
        cp "internal/storage/${f}" "${TEMP_SQLC}/${f}"
    done

    sqlc generate

    for f in "${SQLC_FILES[@]}"; do
        if [ ! -f "internal/storage/${f}" ]; then
            echo "Error: sqlc generate failed to produce internal/storage/${f}" >&2
            exit 1
        fi
        if ! cmp -s "${TEMP_SQLC}/${f}" "internal/storage/${f}"; then
            echo "Error: sqlc generate produced drift in internal/storage/${f}" >&2
            exit 1
        fi
    done
    rm -rf "${TEMP_SQLC}"
    trap - EXIT

    echo "sqlc code generation verified: output matches repository state."
else
    for f in "${SQLC_FILES[@]}"; do
        if [ ! -f "internal/storage/${f}" ]; then
            echo "Error: sqlc is not installed and pre-generated file internal/storage/${f} is missing" >&2
            exit 1
        fi
    done
    echo "Notice: sqlc not found in PATH; using pre-generated files in internal/storage/."
fi

# 4. Run Go tests
echo "--- Running Go tests ---"
go test -v ./...

# 5. Run Go vet
echo "--- Running go vet ---"
go vet ./...

# 6. Build binaries
echo "--- Compiling Go binaries ---"
mkdir -p bin
go build -ldflags="-s -w" -o bin/nodus ./cmd/nodus
go build -ldflags="-s -w" -o bin/nodus-fixture ./cmd/nodus-fixture

echo "=== Build succeeded! ==="
echo "Binaries produced:"
echo "  - bin/nodus"
echo "  - bin/nodus-fixture"
