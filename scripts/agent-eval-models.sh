# Shared by the opt-in live evaluations. Read just the named credentials,
# never source an environment file as shell code.
load_eval_key() {
  local name="$1" value
  if [[ ! "$name" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]]; then
    echo "Expected a credential environment variable name" >&2
    return 2
  fi
  if [[ -z "${!name:-}" && -f .env ]]; then
    value="$(sed -n "s/^${name}=//p" .env | head -1)"
    value="${value%\"}"; value="${value#\"}"
    value="${value%\'}"; value="${value#\'}"
    export "$name=$value"
  fi
  if [[ -z "${!name:-}" ]]; then
    echo "Set $name in the environment or .env" >&2
    return 2
  fi
}

# Only an explicitly configured Ax profile can receive decision inputs.
load_eval_selection() {
  : "${GJ_AGENT_SELECTION_PROVIDER:?Set GJ_AGENT_SELECTION_PROVIDER to an Ax profile}"
  : "${GJ_AGENT_SELECTION_MODEL:?Set GJ_AGENT_SELECTION_MODEL to the decision model}"
  : "${GJ_AGENT_SELECTION_API_KEY_ENV:?Set GJ_AGENT_SELECTION_API_KEY_ENV to its key variable name}"
  load_eval_key "$GJ_AGENT_SELECTION_API_KEY_ENV"
  echo "Ax selection: $GJ_AGENT_SELECTION_PROVIDER / $GJ_AGENT_SELECTION_MODEL"
}
