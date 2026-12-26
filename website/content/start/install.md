---
title: "Install"
description: "Install the DeepORG command, start it, and connect an AI client."
nav_group: "start"
doc_kind: "guide"
weight: 10
---

## Install the CLI

Use the install script when you want the native CLI binary:

```bash
curl -fsSL https://deeporg.io/install.sh | bash
deeporg version
```

The command is `deeporg`. The old name, `graphjin`, still works as an alias.

With Homebrew:

```bash
brew install dosco/deeporg/deeporg
```

## Start it

```bash
# Generate once. Save this value in your secret manager and reuse it on every start.
export DEEPORG_SECRET_KEY="$(openssl rand -hex 32)"
deeporg
```

The first start needs a fresh store. If you used an earlier release, [choose a new store first](/start/accounts/). Keep the secret key for future restarts.

DeepORG starts and opens a setup page in your browser. You create an admin account, connect a database or choose the sample data, and choose a model. There is no config file to write. The [quick start](/start/quick-start/) goes through the steps, and [Set Up And Deploy](/start/deploy/) shows each screen and how to put it on a server.

If you forget your password, ask an admin for a new password link. If you are the only admin, make the link yourself on the machine DeepORG runs on:

```bash
deeporg reset-password you@example.com
```

{{< verified by="TestAdminChangesRolesResetsPasswordsAndRemovesPeople" file="cmd/agentic_people_test.go" line="25" >}}

## Connect Claude Code

Sign in to the console, open **Connect**, and copy the command it shows. For Claude Code it looks like this, with your server's address:

```bash
claude mcp add --transport http --scope user deeporg http://127.0.0.1:8080/api/v1/mcp
```

Claude Code then signs in as you in your browser, so there is no token to copy. `deeporg mcp add claude <url>` does the same from the terminal, and `deeporg mcp add codex <url>` sets up Codex. If an earlier version added the server as `GraphJin` or `graphjin`, adding it again replaces that entry. See [MCP](/agentic/mcp/) and [OAuth](/agentic/oauth/) for other ways to sign clients in.

## Other ways to run it

Most people never need these.

**Try a demo company.** `deeporg serve --demo` extracts the built-in SaaS ops demo (SQLite, no Docker) to `./graphjin-demo` and starts it with data already filled in. With a model key in the environment, the built-in agent is on too. The other [demos](/start/demos/) run from a copy of the repository with `--path examples/<name>`.

**Try it in your AI client with nothing running.** This needs no server, no config file and no model key, because your AI client's own model does the reasoning:

```bash
claude mcp add deeporg -- deeporg mcp --demo
codex mcp add deeporg -- deeporg mcp --demo
```
