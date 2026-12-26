# DeepORG 4 accounts and users

DeepORG 4 starts with a fresh control store. Start with an empty store when upgrading from v3. Existing v4.0.0 stores keep their user, account and membership IDs when upgraded. Keep the old store and key with the old binary. Do not run mixed versions against one store. The [operator guide](../website/content/start/accounts.md) covers setup, access rules and HTTP paths.

## Identity and work ownership

The application stores three independent, generated integer keys. HTTP clients should preserve the decimal strings exactly, including values beyond JavaScript's safe integer range.

| Table | Meaning of its ID |
| --- | --- |
| `workspace_users` | One user across all accounts for this login |
| `workspace_accounts` | One account |
| `workspace_members` | One grant to a user in an account |

The private credential key binds a local login to its instance. A password reset keeps that instance. Removing and recreating the login changes it. A verified external issuer and subject identify a login across source namespaces. Direct installation-signed JWTs without an issuer have a separate scope. Email is never sufficient to join logins.

Signing in can register a person with zero accounts. The first installation admin gets an explicit membership when setup creates the first account. Every account uses the same directory and membership grants. The installation admin can administer the list without a data grant. An account admin can administer that account’s list. The data path checks membership and the user’s source role separately.

Work records use the account ID and the immutable **membership ID** in `owner_id`. This makes the owner distinct from the global user and from any source identity. Removing a member retires that grant. Adding them back issues a fresh ID. Background work must resolve the original grant and check the credential instance for a local login. The service identity for a delegated action changes who executes the query while retaining the work owner's grant.

## Source data and permissions

Use `artifactUserID` and `workAccountID` for work. Use the source identity variables for database rules. New grants use numeric DeepORG IDs for source rules. Existing provider-bound grants retain their verified issuer, namespace and source user bindings. Apply row restrictions before exposing a shared data source. A membership alone does not partition customer tables.

Unprefixed work endpoints work for a login with a single account in its membership history. Callers who choose an account use the prefixed path. Explicit account paths check the current grant before dispatch. Only Inbox combines authorized reads. Selecting or marking an item still uses its originating account. Use SSE for authenticated subscriptions. The synthetic walkthrough uses its own source identities.

## Verification

Run `go test ./serv -run '^TestWorkspace'` and `npm --prefix serv/web test`. The tests cover login collisions, old store refusal, issuer and namespace boundaries, revocation, account selection and re-enrollment. With the model credentials available, `bash scripts/agent-first-routine-eval.sh` starts a temporary installation, connects a separate SQLite database and checks account isolation, delivery, private follow-ups and revocation with Luna and Jev. Set `GJ_FIRST_ROUTINE_ACCOUNT=finance` to run the same lifecycle in a separately created account.
