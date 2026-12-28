---
title: "Share a conversation with a teammate"
description: "Choose who will read your chat, see where their access stops and preview the exact text before you send it."
nav_group: "agentic"
doc_kind: "guide"
weight: 7
---

You asked when a truck leaves, what a second one costs and whether you can book it. Jo handles dispatch and needs the next step. Mina works in Finance and can also see the contract.

Try both names in this example. With Jo selected, add a summary to see how you can pass along the decision while keeping the rate private. Nothing here sends a message.

{{< share-preview >}}

## Send the part they need

1. Open a saved chat in DeepORG and choose **Share**. Pick a teammate in the same [account](/start/accounts/) by local email or membership ID.
2. Choose the last reply you want them to see. Select **Check access**. Only you see the result. Open **Check each reply** to see where access stops and why.
3. Choose what to include. The default ends before the first restricted question and answer. If your organization allows it, you can add a summary or explicitly share all the selected text, including private details. If even the first answer is restricted, you may have the option to share a summary alone.
4. Choose **Preview as recipient**. Read your questions too. A number you typed can reveal as much as an answer. A summary or extra text needs your explicit approval for this person.
5. Confirm the share. Your teammate gets a personal link in **Inbox**. You can also copy it from **People with a link**.

The link opens a read-only page after sign-in. It shows the text you approved. Your teammate can’t run queries as you, see your private run details or continue the conversation. Forwarding the link to someone else gives them no access.

## Write a useful summary

Say who needs to do what and what they must wait for. For Jo, “Wait for Finance to approve a second truck before booking it” keeps the instruction without quoting the price.

Write it yourself or choose **Draft with AI**. DeepORG sends the restricted messages to your configured lead model to draft next steps. A separate call checks the draft against both parts of the chat for missing work and private details. If the draft fails, DeepORG can try one revision and check it again.

**Read the summary alongside the visible replies.** A teammate may be able to work out a private amount by subtracting two public figures from a total. The model can miss clues, and it doesn’t check your manual edits automatically. Drafting never sends a message.

## Update or close a link

New replies stay private. Open **Share** again and choose **Share latest replies** to update one person’s link. **Remove access** closes it. Anything they already read or copied stays with them.

If either of you loses required data access, the link stops opening. If someone leaves the account and rejoins, you need to share again. Their old link stays closed. You can still see the original share in **Sharing history**.

## How the access check works

Open **Sources queried** on a saved reply to see the tables and fields DeepORG used. The record includes data used to filter or join rows, even if the answer never mentions those fields. DeepORG checks these records against both people’s permissions. It stops at the first restricted question because a later answer might repeat the private detail without making another query.

Sharing is available for ordinary saved web chats with verified access. If a reply used private memory, a skill or a data change, or DeepORG lacks a complete record, try ending the share at an earlier reply. An AI summary can’t override these limits.

Administrators can use `threads.no_disclosure` to prevent sharing restricted text or summaries for particular sources. Setting it to `["*"]` lets teammates share only what the recipient already has permission to read. See the [configuration reference](/reference/config-reference/) and the [technical guide and HTTP API](https://github.com/dosco/deeporg/blob/master/docs/proposals/shared-thread-access.md).

{{< verified by="TestSharedThreadIntelligentBoundary" file="serv/thread_disclosure_test.go" >}}
{{< verified by="TestSharedThreadRevocation" file="serv/thread_shares_test.go" >}}
