# DeepORG identity migration, phases 1 and 2

A DeepORG installation assigns durable numeric user and account IDs in its existing SQL control store. The HTTP API encodes the IDs as decimal strings. A user ID is installation-wide. Membership records link one user to multiple accounts and carry an account role, active state, and a generation. Installation admin and account admin are separate permissions.

## Sign-in and legacy ownership

- A local sign-in maps by the existing verified local user ID and its account instance. A password reset preserves that instance. Removing and recreating a login produces a new numeric user.
- An external JWT maps by verified issuer and subject. DeepORG's built-in OIDC issuer preserves the upstream identity in its signed namespaced subject. Email is useful for existing authorization rules and is never used to link external logins. Linking different issuers or subjects to one user requires a future explicit linking flow.
- An existing deployment keeps its accountless scope as the default account. A verified namespace claim can bind an existing named account. Membership in a legacy named account still requires the login's current verified namespace. Numeric IDs do not grant access merely because a caller can supply them.
- Legacy paths still use their existing auth scope. The numeric alias for a legacy account retains its original database and work identity bindings. A new account uses a reserved scope of the form `deeporg-account:<id>` and a membership-scoped work alias. Configure account-scoped source values using that scope. Existing table and row policies continue to control shared sources. A new account grants no installation privileges.

The directory is created additively when an agentic deployment has a control store and verified login configured. Registered users are resolved from the same control store after restarts. The store must be backed up and restored with the rest of DeepORG state.

## Preview and cutover

`GET /api/v1/setup/identity-migration` is installation-admin-only and read-only. It inventories legacy record ownership from the control store, including review documents and run events through their parent run. It reports a mapped candidate only where a legacy account and owner pair has one recorded login. Missing mappings are unresolved and multiple candidates are ambiguous. Opaque-scope tables have separate counts and need a dedicated mapping plan. The preview displays up to 500 groups with complete counts for the tables it inventories.

Run the preview again after users have signed in. Record its results, and resolve ambiguous owners and scope aliases before planning a later backfill. Phases 1 and 2 introduce the directory and account-scoped requests. They leave old row IDs, GraphQL business identities, and stored review or routine authority in their existing scopes. No migration endpoint applies rewrites.

## Verification

Run `go test ./serv -run 'TestWorkspace|TestLocalAccount|TestNotificationsAccountScope'` and `npm --prefix serv/web test`.

Run `bash scripts/agent-first-routine-eval.sh` with `OPENAI_API_KEY` and `TYPESAFE_API_KEY` to start an isolated install with customer-style SQLite data. The eval checks stable numeric IDs, one login across accounts, legacy thread continuity, cross-account denial, membership revocation and rejoining, and the migration preview. It uses Luna for the routine draft and report follow-ups, and Jev to suggest a review choice. It checks the answers against the database and verifies that humans still own approval and scheduling.
