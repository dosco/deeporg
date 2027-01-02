---
title: "Universal Documents"
nav_group: "product"
description: "Edit a document with your team and your AI agent. Share selected sections, ask about a spreadsheet cell and compare saved reports."
landing: true
---

<header class="document-hero">
  <div>
    <p class="dx-kicker"><b>Universal Documents</b></p>
    <h1>Turn a chat answer into a live document.</h1>
  </div>
  <div>
    <p>Choose <strong>Save as document</strong> in chat. Your team can edit the page together and ask DeepORG to add live charts and tables from your database.</p>
    <div class="home-actions"><a class="button-primary" href="#try-it">Try an example</a><a class="button-secondary" href="#share-sections">See sharing controls</a><a class="button-secondary" href="#saved-reports">See history</a></div>
  </div>
</header>

{{< document-tour >}}

<section id="share-sections" class="document-story" aria-labelledby="share-sections-title">
  <div class="dx-value-copy">
    <h2 id="share-sections-title">Share the sections a teammate needs</h2>
    <p>Give the next shift access to the handoff note and the live ticket count. Keep a private section for the draft staffing plan. Choose whether the recipient can view or edit the sections you share, then use <strong>Preview access</strong> to see what they can open today.</p>
    <p>Editors can work in the same note or spreadsheet and see each other’s cursors and cell selections. If someone only needs the figures you reviewed, share a saved report as a read-only snapshot. As the owner, you can revoke a live share from the same panel.</p>
    <div class="dx-links"><a class="dx-more" href="/permissions/">See how access is checked</a></div>
  </div>
  {{< product-shot name="document-sharing" subject="document sharing controls" alt="Casey’s access preview lists the shift handoff note and open ticket count. The draft staffing plan is unselected." caption="Preview what a teammate can see before granting access." >}}
</section>

<section class="document-story" aria-labelledby="document-work-title">
  <div class="dx-value-copy">
    <p class="dx-kicker"><b>Spreadsheets and chat</b></p>
    <h2 id="document-work-title">Ask about a single cell.</h2>
    <p>Your team can handle 12 tickets. The spreadsheet adds the live count of three open tickets to the five you expect this afternoon. Cell B6 shows you have room for four more.</p>
    <p>What if seven come in instead? Select B6 and choose <strong>Ask about B6</strong>. Your private chat includes a preview of the cell. You can also attach a chart, a passage or the whole document.</p>
    <p>Asking leaves the page unchanged. Choose <strong>Edit B6 in chat</strong> to let the agent edit just that cell for one request.</p>
  </div>
  <div class="document-pair">
    {{< document-shot "spreadsheet" "Support capacity plan" "Cell B6 subtracts eight expected tickets from a capacity of twelve. Its menu offers Ask about B6 and Edit B6 in chat." >}}
    {{< document-shot "ask-about-cell" "A cell attached to a question" "A draft chat message includes B6 and its value of 4. The question asks how many tickets the team can take if seven more arrive instead of five." >}}
  </div>
</section>

<section id="saved-reports" class="document-story document-story--flip" aria-labelledby="saved-reports-title">
  <div class="dx-value-copy">
    <p class="dx-kicker"><b>Version history</b></p>
    <h2 id="saved-reports-title">See what changed between shifts.</h2>
    <p>Four tickets were open at handoff. Now there are three. Comparing the reports shows that the team resolved a high-priority ticket. The urgent one is still open.</p>
    <p>Each edit creates a version of the page. Choose <strong>Save report</strong> to keep a snapshot of the figures you reviewed, even as the live data changes.</p>
    <p>As the owner, hover over the strip at the top to preview past edits and snapshots. Select a snapshot and choose <strong>Compare</strong> to see two side by side. <strong>Back to live</strong> returns you to the latest numbers.</p>
  </div>
  {{< document-shot "report-history" "Two saved reports" "Before and after the handoff, high-priority tickets drop from two to one. The normal and urgent counts stay at one each." >}}
</section>

<section class="document-story" aria-labelledby="document-alert-title">
  <div class="dx-value-copy">
    <p class="dx-kicker"><b>Schedules and alerts</b></p>
    <h2 id="document-alert-title">Get a heads-up when the queue grows.</h2>
    <p>Open a saved report and choose <strong>Schedule this report</strong>. In this example, DeepORG checks the queue every weekday at 9 am UTC and alerts you if more than 10 tickets are open.</p>
    <p>You can also send each new report to your teammates through Inbox. Your alerts and any follow-up investigation stay private.</p>
    <p>On a private report, you can ask the agent to investigate a change and draft a new handoff note. Try the rule on past reports to see when it would have run.</p>
  </div>
  {{< document-shot "ticket-alert" "A weekday ticket alert" "A schedule set for weekdays at 9 am UTC checks whether the number of open tickets is above 10." "right" >}}
</section>

<section class="document-story" aria-labelledby="document-access-title">
  <div class="dx-value-copy">
    <p class="dx-kicker"><b>Sharing and approvals</b></p>
    <h2 id="document-access-title">You decide who can change what.</h2>
    <p>Documents start private. Only the owner can grant access, and sharing a page never grants access to the underlying database.</p>
  </div>
  <div class="document-questions">
    <details open>
      <summary>Can my team edit together?</summary>
      <p>Give teammates view or edit access in your account. Editors can write in the same note and see each other’s cursors and selected cells. Live data uses each person’s own permissions. To share just the figures you reviewed, send a read-only snapshot instead. Your chat stays private.</p>
    </details>
    <details>
      <summary>Can I restore a previous version?</summary>
      <p>As the owner, select an earlier edit in the history strip and choose <strong>Restore</strong>. DeepORG saves it as a new version and refreshes the data. Later edits and saved reports stay in your history.</p>
    </details>
    <details>
      <summary>Can I protect a decision from agent edits?</summary>
      <p>Yes. In <strong>Agent maintenance</strong>, protect the section with the decision. You can turn agent edits off, allow direct edits or require your approval when approvals are enabled. The agent can still refresh the numbers if you allow it.</p>
    </details>
    <details>
      <summary>Does editing a table change the database?</summary>
      <p>Edits to a table you create stay in the document. A table linked to your database reads the latest rows. Add a date range or a dropdown to filter the numbers on the page. To update a record, add a form and review the proposed change before you submit it. Your team’s approval rules still apply.</p>
    </details>
    <details>
      <summary>Can I start with a blank page or a table?</summary>
      <p>Yes. Choose <strong>New document</strong> to start with a note or a table. You can add an image with a caption and a description. In a table, add people, colored tags, dates, numbers and attachments. You can preview images and download PDFs, spreadsheets in CSV format and text files. The agent receives only the image descriptions and file details.</p>
    </details>
  </div>
</section>

<section id="try-it" class="document-story" aria-labelledby="try-documents-title">
  <div class="dx-value-copy">
    <p class="dx-kicker"><b>Try it yourself</b></p>
    <h2 id="try-documents-title">Make your first handoff.</h2>
    <p>Choose <strong>Use sample data</strong> during setup. In <a href="/start/accounts/#give-members-an-access-label">account access</a>, use a label with the <strong>user</strong> role and permission to read the sample data. Try this request in a private chat without a bot.</p>
    <div class="home-actions"><a class="button-primary" href="/start/quick-start/">Set up DeepORG</a><a class="button-secondary" href="https://github.com/dosco/deeporg/blob/master/docs/DOCUMENTS.md">Read the document guide</a></div>
  </div>
  <div class="document-example">
    <div data-code-block>
      <pre>Create a document called Support handoff. Start with a note for the next shift. Show how many support tickets are open and add a bar chart of all tickets by status.</pre>
      <button class="button-secondary" type="button" data-copy-code>Copy request</button>
    </div>
    <p>Open the document from the reply. Choose <strong>Add table</strong> for your team’s next steps, then use <strong>Save report</strong> in the three-dot menu to keep today’s numbers.</p>
  </div>
</section>
