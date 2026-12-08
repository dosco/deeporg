---
title: "Quick Start"
description: "Install DeepORG, run one command, and ask your first question about your own data."
nav_group: "start"
doc_kind: "guide"
weight: 5
---

This page takes you from nothing to a first answer from your own data. It takes about five minutes, and you do not write a config file. To see a picture of each screen, read [Set Up And Deploy](/start/deploy/).

## 1. Install and start

[Install the CLI](/start/install/), then run it:

```bash
curl -fsSL https://deeporg.io/install.sh | bash
deeporg
```

DeepORG starts and opens a setup page in your browser. If it cannot open a browser, it prints the link for you to open.

It keeps its own files in `~/.deeporg/`: a small start config and a database for its own data. Nothing is written to the directory you ran it in. If port 8080 is already in use on your computer, DeepORG uses the next free port and tells you which.

## 2. Create your admin account

The first screen asks for an email and a password. This is the account you sign in with, and the one that can change settings later.

## 3. Connect your data

Paste your database's connection URL, such as `postgres://user:password@host:5432/database`, or fill in the host, user and database name separately. DeepORG tests the connection before it saves it, and then tells you how many tables it found. If the connection fails, the page says why and what to change.

If you have no database to hand, choose **Use sample data**. It connects a small sample company: accounts, users, subscriptions, invoices, payments, support tickets and usage events.

By default everyone who signs in can read every table in the databases you connect, and nobody can write to them. Later, in **Admin → Setup**, you can make a table readable by admins only, or by nobody, and make roles that show some people only some rows.

## 4. Choose a model

The built-in agent uses a model from a provider you have an account with: OpenAI, Anthropic or Google Gemini. Paste an API key. DeepORG checks it with one small request and keeps it encrypted.

You can leave this for later. Until you choose a model, the built-in agent is off.

## 5. Ask your first question

Setup ends on the agent page, with a few questions suggested from your own tables, such as "How many accounts are there?". Pick one, or type your own.

## Connect Claude Code

You can also ask from Claude Code. Open **Connect** in the console and copy the command it shows:

```bash
claude mcp add --transport http --scope user deeporg http://127.0.0.1:8080/api/v1/mcp
```

Then start Claude Code, type `/mcp`, choose `deeporg` and then Authenticate. Your browser opens on DeepORG, where you choose **Allow**. Claude Code signs in as you, so there is no token to copy.

Claude Code gets its answers by asking DeepORG's built-in agent, so choose a model first.

## Invite your team

Open **Admin → Setup**, enter a teammate's email, and send them the link it makes. They choose their own password. The same page is where you connect another database or change the model.

That page also lists everyone who has an account. You can make someone an admin, give them a link to choose a new password, or remove them. If you are the only admin and you lose your own password, run `deeporg reset-password you@example.com` on the machine DeepORG runs on.

## Run it on a server

Set the address to listen on, then open the setup link DeepORG prints. The link is written for the server itself, so replace the host with the server's address if you open it from another computer.

```bash
DEEPORG_LISTEN=0.0.0.0:8080 deeporg
```

DeepORG keeps its own data in a local file, so the server needs a disk that survives restarts. If it has none, DeepORG can keep that data in a Postgres database.

[Set Up And Deploy](/start/deploy/#part-2-put-it-on-a-server) goes through a server step by step: Docker, a server with no disk, HTTPS, inviting your team and what to back up.

## Next steps

- Read [Set Up And Deploy](/start/deploy/) for a picture of each screen and the full server setup.
- Plan a company-wide rollout with [Roll it out](/rollout/): who sees what, your company's terms, and recurring work for the agent.
- Learn what the [built-in agent](/agentic/server-agent/) does with a question.
- Choose who can read each table when you [invite your team](/start/deploy/#4-invite-your-team).

## Running from config files instead

You only need this if you run DeepORG as an API service for your own application, with [saved queries](/start/saved-queries/) and no agent. Before the setup page existed, DeepORG was configured with YAML files, and that still works. If the directory you start it in has a `config/` folder, DeepORG uses those files and shows no setup page. `deeporg serve new my-api` writes a project with one database in it, and [First Query](/start/first-query/) shows how to query it.
