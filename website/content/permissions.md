---
title: "Permissions"
type: "product"
nav_group: "product"
headline: "Check access before you grant it."
description: "Ask what a teammate can access, review the proposed change and grant a report view that expires. Follow one support handoff in the DeepORG console."
landing: true
actions:
  - label: "See the access walkthrough"
    href: "/permissions/#permission-walkthrough"
  - label: "Set up account access"
    href: "/start/accounts/"
---

<div class="permission-walkthrough">
  <section id="permission-walkthrough" class="document-story document-story--flip" aria-labelledby="permission-walkthrough-title">
    <div class="dx-value-copy">
      <h2 id="permission-walkthrough-title">Ask what Casey can access</h2>
      <p>Maya opens <strong>People &amp; access</strong> and chooses <strong>Ask about access</strong>. She asks whether Casey can read the Ops source. The Permissions Agent checks Casey’s <strong>Handoff reviewer</strong> profile and shows that it has no eligible data sources.</p>
      <p>Casey needs the status of one ticket for a shift handoff. Maya can use a published report that covers just that field.</p>
    </div>
    {{< product-shot name="permissions-casey-check" subject="the Permissions Agent checking Casey’s current access" alt="The Permissions Agent answers Maya’s question about Casey and the Ops source. It shows the Handoff reviewer profile and zero eligible sources." caption="The account check shows Casey’s assigned profile and source eligibility." >}}
  </section>

  <section id="temporary-access" class="document-story" aria-labelledby="temporary-access-title">
    <div class="dx-value-copy">
      <h2 id="temporary-access-title">Review one report view</h2>
      <p>Maya asks for one view of the published <strong>Ticket status</strong> report within one hour. She chooses <strong>Check access and preview</strong> and verifies the recipient, ticket, field and deadline on the review card.</p>
      <div class="document-example">
        <div data-code-block>
          <pre>Give Casey the Ticket status report for one hour and one use for a shift handoff. Keep the access profile unchanged.</pre>
          <button class="button-secondary" type="button" data-copy-code>Copy request</button>
        </div>
      </div>
    </div>
    {{< product-shot name="permissions-ticket-preview" subject="the one-view Ticket status grant before approval" alt="The access review lists Casey, the status field on ticket 42, one view and the deadline. An Approve one view button confirms the exact scope." caption="The preview shows the exact report, recipient, use limit and deadline before approval." >}}
  </section>

  <section id="permission-granted" class="document-story document-story--flip" aria-labelledby="permission-granted-title">
    <div class="dx-value-copy">
      <h2 id="permission-granted-title">Approve the one-view grant</h2>
      <p>Maya selects <strong>Approve one view</strong>. DeepORG records the decision and confirms that Casey can open the report once before the deadline.</p>
    </div>
    {{< product-shot name="permissions-ticket-approved" subject="the confirmed temporary grant for Casey" alt="The approved access review confirms that Casey can open the Ticket status report once before the deadline and that Casey’s profile is unchanged." caption="The console confirms the one-view grant after Maya approves it." >}}
  </section>

  <section id="open-ticket-report" class="document-story" aria-labelledby="open-ticket-report-title">
    <div class="dx-value-copy">
      <h2 id="open-ticket-report-title">Open just the approved report</h2>
      <p>Casey chooses <strong>Open report</strong> in <strong>My access</strong>. The private result shows ticket 42’s status. DeepORG records that the single view was used, and Casey keeps their existing profile and ordinary source permissions.</p>
    </div>
    {{< product-shot name="permissions-ticket-open" subject="Casey’s private ticket status result" alt="Under My access, the Ticket status grant shows one of one uses claimed. The private result shows only the status, Waiting for customer reply." caption="Casey sees the approved status field, and the report shows that its single view was claimed." >}}
  </section>
</div>

<section id="effective-access" class="document-story" aria-labelledby="effective-access-title">
  <div class="dx-value-copy">
    <h2 id="effective-access-title">Find the rule that decides access</h2>
    <p>Say a quality analyst can see inspection results but can’t update a failed inspection. In <strong>My access</strong>, they can check their source access and whether they can change a particular row they can already see. An account admin can look up which people are eligible to use a source and which access profiles they have.</p>
    <p>An installation admin sets the sources an account can use. Within those limits, an access profile assigns a data role and can narrow source access further. The data rules still decide which tables, rows and columns the person can use. Bots working for that person use their current permissions.</p>
    <div class="dx-links"><a class="dx-more" href="/why/your-rules/">See how data rules are enforced</a></div>
  </div>
  {{< product-shot name="permissions" subject="People and access" alt="Casey’s membership shows a Support reader profile and read eligibility for the sample source." caption="Open a teammate’s membership to see their access profile and eligible sources." >}}
</section>

<section id="review-and-expire" class="document-story" aria-labelledby="review-and-expire-title">
  <div class="dx-value-copy">
    <h2 id="review-and-expire-title">Preview who a standing access change affects</h2>
    <p>Before applying a draft, review which members and pending invitations it affects. Save the changes together with a comment, then open <strong>History</strong> to see who changed access and when.</p>
    <p>In this example, the draft affects one member. Applying it would remove that member’s Support reader profile and keep their account membership active.</p>
  </div>
  {{< product-shot name="permissions-review" subject="account access impact review" alt="The draft affects one member and would remove Casey’s access profile, data role and sample source access." caption="Review the effect of a draft before choosing Apply changes." >}}
</section>

<section class="document-story" aria-labelledby="permissions-sharing-title">
  <div class="dx-value-copy">
    <h2 id="permissions-sharing-title">Check what someone will see before you share</h2>
    <p>Preview a conversation as each recipient before you invite them. In a Universal Document, share the whole page or select sections. DeepORG checks the underlying data for each reader when they open the shared work.</p>
    <div class="dx-links"><a class="dx-more" href="/agentic/sharing/">Share a conversation</a><a href="/documents/#share-sections">Share a document</a></div>
  </div>
</section>
