# DeepORG 4 accounts and users

DeepORG 4 starts with a fresh control store. It has no identity import, preview or in-place upgrade. Keep the old store and key with the old binary. Do not run mixed versions against one store. The [operator guide](../website/content/start/accounts.md) covers setup, access rules and HTTP paths.

## Identity and work ownership

The application stores three independent, generated integer keys. HTTP clients should preserve the decimal strings exactly, including values beyond JavaScript's safe integer range.

| Table | Meaning of its ID |
| --- | --- |
| `workspace_users` | One user across all accounts for this login |
| `workspace_accounts` | One home or additional account |
| `workspace_members` | One grant to a user in an account |

The private credential key binds a local login to its instance. A password reset keeps that instance. Removing and recreating the login changes it. A verified external issuer and subject identify a login across source namespaces. Direct installation-signed JWTs without an issuer have a separate scope. Email is never sufficient to join logins.

The home account comes from the login authority and verified source namespace. The directory only lists the home for the current namespace, plus active grants to additional accounts. The local home gets its roles from the local sign-in store. Additional account administrators can manage membership. Their installation admin role does not carry over to data access in those accounts.

Work records use the account ID and the immutable **membership ID** in `owner_id`. This makes the owner distinct from the global user and from any source identity. Removing a member retires that grant. Adding them back issues a fresh ID. Background work must resolve the original grant and check the credential instance for a local login. The service identity for a delegated action changes who executes the query while retaining the work owner's grant.

## Source data and permissions

Use `artifactUserID` and `workAccountID` for work. Use the source identity variables for database rules. For an external home, preserve verified source user and namespace values. For local and additional accounts, the data user and account are the numeric DeepORG user and account. Apply row restrictions before exposing a shared data source. A membership alone does not partition customer tables.

Authenticated unprefixed work uses the home grant. Explicit account paths check the current grant before dispatch. Only Inbox combines authorized reads. Selecting or marking an item still uses its originating account. Use SSE for authenticated subscriptions. The synthetic walkthrough uses its own source identities.

## Verification

Run `go test ./serv -run '^TestWorkspace'` and `npm --prefix serv/web test`. The tests cover login collisions, old store refusal, issuer and namespace boundaries, revocation, account selection and re-enrollment. With the model credentials available, `bash scripts/agent-first-routine-eval.sh` starts a temporary installation, connects a separate SQLite database and checks account isolation, delivery, private follow-ups and revocation with Luna and Jev.
