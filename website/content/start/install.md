---
title: "Install"
description: "Run DeepORG on your laptop or deploy it for your team."
nav_group: "start"
doc_kind: "guide"
weight: 10
---

## Set up with a coding agent

Paste this into Codex, Claude Code or Cursor. Your agent guides the install, and you finish setup in your browser.

{{< deploy-prompt >}}

<details class="install-option">
<summary>Add the deployment skill with npx</summary>

Run this in the folder you use with your coding agent. Choose your agent in the installer, then ask it to use `deeporg-deploy` to set up DeepORG. The Skills CLI requires Node.js 22.20 or newer.

```bash
npx skills add https://deeporg.io/skills/deeporg-deploy/SKILL.md
```

[Read the deployment skill](/skills/deeporg-deploy/SKILL.md).

</details>

## Install it yourself {#install-the-cli}

To start on your laptop, run these commands in a terminal. Save the installation key and reuse it on every restart.

<span id="start-it"></span>

```bash
curl -fsSL https://deeporg.io/install.sh | bash
export DEEPORG_SECRET_KEY="$(openssl rand -hex 32)"
deeporg
```

Open the setup link to create your admin login, connect your data or try the sample company, and verify a read. Follow the [local quick start](/start/quick-start/) or the [server deployment guide](/start/deploy/#part-2-put-it-on-a-server).

<details class="install-option">
<summary>Install with Homebrew or move from an older release</summary>

With Homebrew, replace the first command above with `brew install dosco/deeporg/deeporg`. Check your installation with `deeporg version`. The old command, `graphjin`, also works.

If you are moving from DeepORG 3, [choose a fresh installation store](/start/accounts/#starting-fresh-with-deeporg-4).

</details>

## Reset your password

If you forget your password, ask an admin for a new password link. If you are the only admin, make the link yourself on the machine DeepORG runs on:

```bash
deeporg reset-password you@example.com
```

{{< verified by="TestAdminChangesRolesResetsPasswordsAndRemovesPeople" file="cmd/agentic_people_test.go" line="25" >}}

## Connect Claude Code after setup {#connect-claude-code}

Sign in to the console, open **Connect**, and copy the command it shows. For Claude Code it looks like this, with your server's address:

```bash
claude mcp add --transport http --scope user deeporg http://127.0.0.1:8080/api/v1/mcp
```

Claude Code opens your browser to sign in. See [MCP](/agentic/mcp/#connect-to-a-running-server) for the Codex command and [OAuth](/agentic/oauth/) for sign-in details.

## Other ways to run it

**Try a demo company.** `deeporg serve --demo` extracts the built-in SaaS ops demo (SQLite, no Docker) to `./graphjin-demo` and starts it with data already filled in. With a model key in the environment, the built-in agent is on too. The other [demos](/start/demos/) run from a copy of the repository with `--path examples/<name>`.

**Connect your AI client to the demo.** Leave the demo running and use the command for your client in a second terminal.

```bash
claude mcp add --transport http --scope user deeporg http://localhost:8083/api/v1/mcp
codex mcp add deeporg --url http://localhost:8083/api/v1/mcp
```
