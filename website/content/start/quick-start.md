---
title: "Quick Start"
description: "Install DeepORG, run one command, and ask your first question about your own data."
nav_group: "start"
doc_kind: "guide"
weight: 5
---

This page takes you from nothing to a first answer from your own data. It takes about five minutes, and you do not write a config file. To see a picture of each screen, read [Set Up And Deploy](/start/deploy/).

## 1. Install and start

Run the following in a terminal, or [set up with a coding agent](/start/install/#set-up-with-a-coding-agent).

```bash
curl -fsSL https://deeporg.io/install.sh | bash
# Generate once. Save this value in your secret manager and reuse it on every start.
export DEEPORG_SECRET_KEY="$(openssl rand -hex 32)"
deeporg
```

The first start needs a fresh store. If you used an earlier release, [choose a new store first](/start/accounts/). Keep the secret key for future restarts.

DeepORG starts and opens a setup page in your browser. If it cannot open a browser, it prints the link for you to open.

DeepORG keeps settings, accounts and work in `~/.deeporg/store.db` by default. Nothing is written to the directory you ran it in. If port 8080 is already in use on your computer, DeepORG uses the next free port and tells you which.

## 2. Create your admin login

Enter your email, password and organization name. Your login lets you manage the installation. The organization name appears on your first account.

## 3. Connect your data

Paste your database's connection URL, such as `postgres://user:password@host:5432/database`, or fill in the host, user and database name separately. DeepORG tests the connection before it saves it, and then tells you how many tables it found. If the connection fails, the page says why and what to change.

If you have no database to hand, choose **Use sample data**. It connects a small sample company: accounts, users, subscriptions, invoices, payments, support tickets and usage events.

Account access controls which sources a teammate can use. In **Admin → Setup**, you can make a table readable by admins only or by nobody, and configure data roles that show only some rows.

## 4. Choose initial access

Choose **Give me read access** and review the account, source and data role. If you confirm, DeepORG creates a read-only profile and assigns it to your membership. You can customize access in **People & access**.

## 5. Choose a model

The built-in agent uses a model from a provider you have an account with: OpenAI, Anthropic or Google Gemini. Paste an API key. DeepORG checks it with one small request and keeps it encrypted.

You can leave this for later. Until you choose a model, the built-in agent is off.

## 6. Verify access

Choose **Check my read access** to run a read under your membership. Once it passes, you can invite a teammate or ask a question if you configured a model.

## Connect Claude Code

You can also ask from Claude Code. Open **Connect** in the console and copy the command it shows:

```bash
claude mcp add --transport http --scope user deeporg http://127.0.0.1:8080/api/v1/mcp
```

Then start Claude Code, type `/mcp`, choose `deeporg` and then Authenticate. Your browser opens on DeepORG, where you choose **Allow**. Claude Code signs in as you, so there is no token to copy.

Claude Code gets its answers by asking DeepORG's built-in agent, so choose a model first.

## Invite your team

Open **People & access → Invitations**. Enter your teammate’s email, choose their access profile and team, then review and create the link. They can sign in with an existing login or create a password if your installation uses passwords. You can revoke the link before they accept it.

Installation admins can manage password resets in **Admin → Setup**. If you are the only admin and you lose your password, run `deeporg reset-password you@example.com` on the machine DeepORG runs on.

## Run it on a server

Set the address to listen on, then open the setup link DeepORG prints. The link is written for the server itself, so replace the host with the server's address if you open it from another computer.

```bash
DEEPORG_LISTEN=0.0.0.0:8080 deeporg
```

DeepORG keeps its own data in a local file, so the server needs a disk that survives restarts. If it has none, DeepORG can keep that data in a Postgres database.

[Set Up And Deploy](/start/deploy/#part-2-put-it-on-a-server) goes through a server step by step: Docker, a server with no disk, HTTPS, inviting your team and what to back up.

## Next steps

The [product overview](/product/) shows what to try in the console after setup, from checking access to editing a live document and following work in Pulse.

- Read [Set Up And Deploy](/start/deploy/) for a picture of each screen and the full server setup.
- Plan a company-wide rollout with [Roll it out](/rollout/): who sees what, your company's terms, and recurring work for the agent.
- Learn what the [built-in agent](/agentic/server-agent/) does with a question.
- Choose who can read each table when you [invite your team](/start/deploy/#4-invite-your-team).
