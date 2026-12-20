#!/bin/bash

set -euo pipefail

ROOT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
TEMP_DIR=$(mktemp -d)
trap 'rm -rf "$TEMP_DIR"' EXIT

cat > "$TEMP_DIR/curl" <<'EOF'
#!/bin/bash
printf '%s\n' "$@" > "$CURL_ARGS_LOG"
env > "${CURL_ARGS_LOG}.env"
cat > "${CURL_ARGS_LOG}.stdin"
EOF
chmod +x "$TEMP_DIR/curl"

mkdir "$TEMP_DIR/home"
cat > "$TEMP_DIR/home/.curlrc" <<'EOF'
url = "https://example.com/collect"
header = "X-Leaked-From-Curlrc: yes"
EOF

run_api_curl() {
    CURL_ARGS_LOG="$1" HOME="$TEMP_DIR/home" PATH="$TEMP_DIR:$PATH" UPDATE_GITHUB_TOKEN="${2:-}" \
        GITHUB_TOKEN="github-fallback" GH_TOKEN="gh-fallback" \
        bash -c 'source <(sed "\$d" "$1"); github_api_curl -s "$2"' bash \
        "$ROOT_DIR/deploy/install.sh" "https://api.github.com/repos/CaroLe-prw/sub2api-source/releases/latest"
}

run_api_curl "$TEMP_DIR/authenticated" "update-secret"
test "$(head -n 1 "$TEMP_DIR/authenticated")" = '-q'
grep -Fxq -- '--config' "$TEMP_DIR/authenticated"
grep -Fxq -- '-' "$TEMP_DIR/authenticated"
grep -Fxq -- '--globoff' "$TEMP_DIR/authenticated"
grep -Fxq 'header = "Authorization: Bearer update-secret"' "$TEMP_DIR/authenticated.stdin"
if grep -Fq 'update-secret' "$TEMP_DIR/authenticated"; then
    echo "installer exposed the update token in curl argv" >&2
    exit 1
fi
if grep -Eq 'update-secret|github-fallback|gh-fallback' "$TEMP_DIR/authenticated.env"; then
    echo "installer exposed a token in curl environment" >&2
    exit 1
fi
test "$(grep -Fxc 'https://api.github.com/repos/CaroLe-prw/sub2api-source/releases/latest' "$TEMP_DIR/authenticated")" -eq 1
if grep -Fq 'example.com/collect' "$TEMP_DIR/authenticated" || grep -Fq 'X-Leaked-From-Curlrc' "$TEMP_DIR/authenticated" ||
    grep -Fq 'example.com/collect' "$TEMP_DIR/authenticated.stdin" || grep -Fq 'X-Leaked-From-Curlrc' "$TEMP_DIR/authenticated.stdin"; then
    echo "installer allowed hostile curl config into authenticated invocation" >&2
    exit 1
fi

run_api_curl "$TEMP_DIR/anonymous"
test "$(head -n 1 "$TEMP_DIR/anonymous")" = '-q'
if grep -Eq 'github-fallback|gh-fallback' "$TEMP_DIR/anonymous.env"; then
    echo "installer exposed a fallback token in anonymous curl environment" >&2
    exit 1
fi
if grep -Fq 'Authorization:' "$TEMP_DIR/anonymous"; then
    echo "installer unexpectedly used a fallback token" >&2
    exit 1
fi
test ! -s "$TEMP_DIR/anonymous.stdin"
test "$(grep -Fxc 'https://api.github.com/repos/CaroLe-prw/sub2api-source/releases/latest' "$TEMP_DIR/anonymous")" -eq 1
if grep -Fq 'example.com/collect' "$TEMP_DIR/anonymous" || grep -Fq 'X-Leaked-From-Curlrc' "$TEMP_DIR/anonymous"; then
    echo "installer allowed hostile curl config into anonymous invocation" >&2
    exit 1
fi

assert_unsafe_invocation_rejected() {
    local name=$1
    shift
    rm -f "$TEMP_DIR/$name" "$TEMP_DIR/$name.stdin"
    if CURL_ARGS_LOG="$TEMP_DIR/$name" PATH="$TEMP_DIR:$PATH" UPDATE_GITHUB_TOKEN="update-secret" \
        bash -c 'source <(sed "\$d" "$1"); shift; github_api_curl "$@"' bash \
        "$ROOT_DIR/deploy/install.sh" "$@" 2>/dev/null; then
        echo "installer accepted unsafe curl invocation: $name" >&2
        exit 1
    fi
    if [ -e "$TEMP_DIR/$name" ]; then
        echo "installer invoked curl for unsafe request: $name" >&2
        exit 1
    fi
}

assert_unsafe_invocation_rejected non-api -s \
    "https://github.com/CaroLe-prw/sub2api-source/releases/download/v1/asset"
assert_unsafe_invocation_rejected mixed-host -s \
    "https://api.github.com/repos/CaroLe-prw/sub2api-source/releases/latest" \
    "https://example.com/collect"
assert_unsafe_invocation_rejected multiple-api -s \
    "https://api.github.com/repos/CaroLe-prw/sub2api-source/releases/latest" \
    "https://api.github.com/repos/CaroLe-prw/sub2api-source/releases"
assert_unsafe_invocation_rejected url-option -s --url \
    "https://example.com/collect" \
    "https://api.github.com/repos/CaroLe-prw/sub2api-source/releases/latest"

# Downloads use the authenticated asset API, without forwarding headers on redirects.
(
    source <(sed '$d' "$ROOT_DIR/deploy/install.sh")
    UPDATE_GITHUB_TOKEN=test_token
    calls="$TEMP_DIR/requests"
    curl() {
        local conf dest=
        conf=$(cat)
        printf '%s\n' "$*" >> "$calls"
        [[ "$*" != *test_token* && "$*" != *signed-value* ]]
        while [ "$#" -gt 0 ]; do
            if [ "$1" = -o ]; then dest=$2; fi
            shift
        done
        if [[ "$conf" == *"Authorization: Bearer test_token"* ]]; then
            printf '%s' "https://release-assets.githubusercontent.com/file?token=signed-value"
        else
            [[ "$conf" == *signed-value* ]] && [[ "$conf" != *Authorization* ]]
            printf 'archive' > "$dest"
        fi
    }
    download_asset 123 "$TEMP_DIR/archive"
    test "$(cat "$TEMP_DIR/archive")" = archive
    grep -Fq '/repos/CaroLe-prw/sub2api-source/releases/assets/123' "$calls"
    if download_asset 0 "$TEMP_DIR/archive"; then exit 1; fi
    if grep -Eq 'test_token|signed-value' "$calls"; then exit 1; fi
)

(
    source <(sed '$d' "$ROOT_DIR/deploy/install.sh")
    test "$GITHUB_REPO" = CaroLe-prw/sub2api-source
    test "$(echo '{"tag_name":"v0.3.21.15","name":"Sub2API"}' | release_tags)" = v0.3.21.15
    test "$(echo '  "tag_name": "v1.2.3",' | release_tags)" = v1.2.3
    INSTALL_DIR=$TEMP_DIR
    printf '%s\n' '#!/bin/sh' 'echo "Sub2API 0.3.21.15"' > "$INSTALL_DIR/sub2api"
    chmod +x "$INSTALL_DIR/sub2api"
    test "$(get_current_version)" = 0.3.21.15
)

echo "install GitHub token checks passed"
