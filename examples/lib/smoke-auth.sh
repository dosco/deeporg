#!/usr/bin/env bash
# Only for isolated demo fixtures. Their signing keys are public.
b64url() {
  openssl base64 -A | tr '+/' '-_' | tr -d '='
}

# jwt_hs256 <secret> <claims-json> -> prints a signed HS256 JWT
jwt_hs256() {
  local secret="$1"
  local claims="$2"
  local header payload sig
  header="$(printf '%s' '{"alg":"HS256","typ":"JWT"}' | b64url)"
  payload="$(printf '%s' "$claims" | b64url)"
  sig="$(printf '%s.%s' "$header" "$payload" | openssl dgst -sha256 -hmac "$secret" -binary | b64url)"
  printf '%s.%s.%s' "$header" "$payload" "$sig"
}

smoke_bearer_header() {
  local user="$1" role="$2" account="$3" claims token
  claims="$(jq -nc \
    --arg sub "$user" \
    --arg role "$role" \
    --arg acct "$account" \
    --arg rc "${SMOKE_JWT_ROLES_CLAIM:-roles}" \
    '{sub: $sub, account_id: $acct, iat: (now | floor), exp: ((now | floor) + 3600)} + {($rc): [$role]}')" || return 1
  token="$(jwt_hs256 "${SMOKE_JWT_SECRET:?missing demo signing secret}" "$claims")" || return 1
  printf 'Authorization: Bearer %s' "$token"
}
