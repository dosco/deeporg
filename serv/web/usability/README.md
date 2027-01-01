# Understanding access decisions

## Try all twelve jobs with the live Permissions Agent

Install the console dependencies, configure the model as described below and run this command from the repository root.

```sh
scripts/agent-permissions-eval.sh --trial
```

Open the printed loopback link on the same computer. Keep the terminal running and the link private. It gives access to one practice session and the ability to spend model credits. The server closes after eight hours. Relaunch to get a new session. Each exercise starts in a fresh SQLite installation. The real panel uses the normal service handlers with a test login. Invitations, grants, notifications and decisions stay in that installation. The generated invitation link cannot enroll anyone in a real account.

The agent receives your words and the relevant practice account facts. The request for a private report also attaches its identifier and the reviewing admin, as shown in the panel. The exercise text, expected answer and score stay outside the agent. Use only synthetic details. The configured model provider receives the text you type and tool results. Each task allows eight submitted messages. The service may retry an unverified lookup once. Only a person can confirm a change or open a report.

Start each task when ready. Read **Your task**, write a message in your own words and select **Ask agent**. Reply if the agent needs a detail. A preview replaces the message box so you can go straight to its effects and action. Use **Change details** to discard and correct a preview. The Inbox card puts the standing scope first and offers **Reject request** separately from the whole-profile approval. Bot memory results show a separate verified setting for each bot.

For tasks with a question, the choices appear after the lookup or after you act. Pick the choice that matches what you found and select **Submit task answer**. For tasks without a question, select **Finish task** after you act. Both stop the clock and check the saved outcome or successful lookups. **I’m stuck** records an incomplete task or a mistaken action, then lets you move on. The clock includes time waiting for the agent and keeps running after a minute. Refreshing keeps completed tasks and the current clock, and clears the input, preview and private result.

Rate confidence or skip the rating before seeing each score. **Save results** downloads timings, question counts, confidence and outcomes without messages, report contents or links. The server retains the session in memory until it exits.

For a browser regression check use a separate, disposable session. Copy the full printed URL, including its fragment, into the first argument. This test incurs model charges and cannot establish human usability.

```sh
node serv/web/usability/check-live.mjs 'http://127.0.0.1:PORT/#TOKEN' /absolute/path/to/playwright/index.mjs
```

Append `--short` to run a second set of twelve requests in a fresh session. It uses short everyday wording, answers a clarification and revises a proposed deadline before confirmation. It also tests asking about a pending request without naming Inbox and checking memory without listing bot names. Both sets check the final state and the separate memory result for each bot. The Playwright path is optional when the package is installed locally.

### Compare an optional decision model with the lead

[Configure an Ax selection profile](../../../CONFIG.md#optional-ax-decision-models). A complete profile enables permission lookups. Set `GJ_AGENT_SELECTION_PERMISSIONS=false` for a lead-only trial. These opt-in commands use the same lead and issue billable requests.

```sh
scripts/agent-permissions-eval.sh --compare
scripts/agent-permissions-eval.sh --trial
```

The comparison alternates which configuration goes first across five pairs of practice accounts. It checks the returned fields, activity coverage, bot settings and private previews. A selected lookup with `lead_clients=0` finished without consulting the lead. A nonzero count in both columns indicates fallback. Times include authorization and model calls. Each live trial identifies its configured models on screen and in the scorecard. The decision model receives eligible questions and a lookup description. Never enter real customer details.

## See the offline examples

With the console dependencies installed, build the offline examples from the repository root.

```sh
node serv/web/usability/build.mjs /tmp/permissions-assisted.html --example
```

Open the HTML locally. The first request asks for one view of the Ticket status report for Casey within an hour. The other examples cover a team transfer, missing usage evidence and an unsupported temporary edit. They use the actual access panel with simulated responses and no network access. Each accepts only its displayed sentence. Editing the request drops the preview. The examples contain no timer and supply no evidence about model quality or human performance.

## Measure the manual controls

```sh
node serv/web/usability/build.mjs /tmp/permissions-trial.html
npm --prefix serv/web test -- usability/tasks.test.mjs
```

Open the file locally in Chrome. Choose Member or Account admin for six tasks, or Both roles for twelve. Each task starts in a fresh practice account with the real console controls. It cannot change an installation, send an invitation or contact a teammate.

Start each task without hints. Read the prompt, use the console and select **Finish**. For a question, choose your answer after finding evidence in the console. The clock starts when the prompt appears and keeps running if you switch tabs. There is no timeout. Record confidence separately if desired. This optional retrospective choice follows scoring and does not count toward the time. To measure unaided confidence, ask the person to predict the outcome before submitting and record the observation separately.

**Save results** downloads a local JSON file with an anonymous session ID, role, screen width group, automation flag, expected count, completion flag, task times, outcomes and any confidence choices. Text entered in the console is omitted. Saving early creates a partial file. Reloading clears the page. Older files lack completion flags. Compare the rows with the expected task list for the role and count missing tasks separately.

## What to measure with people

Use a fresh session per participant. Include first-time account admins and members. Use one device per session and include phone and desktop sessions. Ask people to work independently without configuration files. Omit names and real account information.

- Count a pass only for a correct answer or saved outcome within 60 seconds. Record a mistaken confirmation even if corrected later. Report fast mistakes separately from slow correct answers.
- Check whether the person can explain which access survives a transfer, who approves a proposal and why a blank write history is inconclusive.
- Report per-task results with errors, missing rows, incomplete actions and uncertainty. The first [human observation](../../../docs/proposals/permissions-plan.md#human-usability-check) illustrates why a successful browser check alone is insufficient.
- Test finding the account menu and using the new free-text flow separately in a disposable live account. Use new people or equivalent unseen requests. The manual exercise starts inside the panels. Two tasks start from prepared cards.

## Reproduce the browser checks

With Chrome and Playwright installed, run

```sh
node serv/web/usability/check.mjs /tmp/permissions-trial.html
node serv/web/usability/check.mjs /tmp/permissions-trial.html /absolute/path/to/playwright/index.mjs /tmp/permissions-assisted.html
```

The optional second argument selects an external Playwright installation. The optional third argument adds the four examples. Checks cover 320, 390, 768, 1024 and 1280 pixels, wrong outcomes, export privacy, account isolation from the network and horizontal overflow. Browser automation only verifies that the paths work.

## Check real model decisions

The live suite sends synthetic prompts and permission facts to the configured model and incurs provider charges. It uses isolated SQLite fixtures with no live account. The default is OpenAI Luna (`gpt-6-luna`) with `OPENAI_API_KEY` supplied by the environment or the repository's local .env file. Set GJ_AGENT_PROVIDER, GJ_AGENT_MODEL and GJ_AGENT_API_KEY_ENV to select another configured provider.

```sh
scripts/agent-permissions-eval.sh
scripts/agent-permissions-eval.sh '^(report|transfer)$'
GJ_PERMISSIONS_SURFACE=chat scripts/agent-permissions-eval.sh '^(read|unverified|profile|one_shift|inactivity|bot|delegation)$'
```

The two Casey cases always exercise the panel. The other seven can also run through a private chat. The suite checks the draft, permitted scope and unchanged state before submission, then verifies the two Casey decisions against saved state. Checks on free-form explanations use selected phrases and need human interpretation. Report model variation separately from human results.

## Fresh-install onboarding and access

Build the embedded console first. The browser runner creates a disposable installation, keeps the setup and invitation links inside the test, and signs in with separate browser sessions. It verifies a real sample invoice read before and after changes to access. It also holds a successful team save through an access refresh and drops invitation responses to verify recovery. The viewport checks cover all eight People & access sections.

~~~
npm --prefix serv/web run build
go build -o /tmp/deeporg-onboarding ./cmd
node serv/web/usability/check-onboarding.mjs /tmp/deeporg-onboarding /absolute/path/to/playwright/index.mjs /tmp/deeporg-onboarding-screenshots
~~~

Set ONBOARDING_CHROME to a local Chrome executable to use it instead of Playwright's Chromium. The restricted-row fixture uses the `sqlite3` command. Set ONBOARDING_SQLITE if that executable is outside your path. The screenshot directory is optional. Pass a previous DeepORG binary as the fourth argument to exercise an upgrade in a separate store. The runner verifies that an invitation issued before upgrade still works and that the old server cannot issue a link through the new preview route. The runner prints the checks it observed. Some checks cover one variant of an acceptance scenario. The [case register](../../../docs/proposals/onboarding-and-access-cases.md) lists the remaining variants and the human trial.
