---
title: "Permissions"
type: "product"
nav_group: "product"
headline: "See what each person and bot can access"
description: "Check what a teammate can read or change, preview the effect of an access change and give someone just enough access to finish a job."
landing: true
actions:
  - label: "Set up account access"
    href: "/start/accounts/"
  - label: "See how rules are enforced"
    href: "/why/your-rules/"
---

<section id="effective-access" class="document-story" aria-labelledby="effective-access-title">
  <div class="dx-value-copy">
    <h2 id="effective-access-title">Find the rule that decides access</h2>
    <p>Say a quality analyst can see inspection results but can’t update a failed inspection. In <strong>My access</strong>, they can check their source access and whether they can change a particular row they can already see. An account admin can look up which people are eligible to use a source and which access profiles they have.</p>
    <p>An installation admin sets the sources an account can use. Within those limits, an access profile assigns a data role and can narrow source access further. The data rules still decide which tables, rows and columns the person can use. Bots working for that person use their current permissions.</p>
  </div>
  {{< product-shot name="permissions" subject="People and access" alt="Casey’s membership shows a Support reader profile and read eligibility for the sample source." caption="Open a teammate’s membership to see their access profile and eligible sources." >}}
</section>

<section id="review-and-expire" class="document-story" aria-labelledby="review-and-expire-title">
  <div class="dx-value-copy">
    <h2 id="review-and-expire-title">Preview who an access change affects</h2>
    <p>Before applying a draft, review which members and pending invitations it affects. Save the changes together with a comment, then open <strong>History</strong> to see who changed access and when.</p>
    <p>In the example, Casey keeps their account membership but loses the profile that let them read the sample source.</p>
  </div>
  {{< product-shot name="permissions-review" subject="account access impact review" alt="The draft affects one member and would remove Casey’s access profile, data role and sample source access." caption="Review the effect of a draft before choosing Apply changes." >}}
</section>

<section id="temporary-access" class="document-story" aria-labelledby="temporary-access-title">
  <div class="dx-value-copy">
    <h2 id="temporary-access-title">Give someone access that expires</h2>
    <p>When someone only needs a published report for a handoff, give them access for one hour and one use. If the Permissions Agent is configured, describe the request in your own words. DeepORG shows who gets access, what it covers and when it ends before you confirm.</p>
  </div>
  <div class="document-example">
    <div data-code-block>
      <pre>Give Casey access to the Ticket status report for one hour and one use. Keep their access profile as it is.</pre>
      <button class="button-secondary" type="button" data-copy-code>Copy request</button>
    </div>
    <p>Use a published report and an active teammate in the selected account. Open <strong>Accounts and access</strong>, then choose <strong>Check access and preview</strong>.</p>
  </div>
</section>

<section class="document-story" aria-labelledby="permissions-sharing-title">
  <div class="dx-value-copy">
    <h2 id="permissions-sharing-title">Check what someone will see before you share</h2>
    <p>Preview a conversation as each recipient before you invite them. In a Universal Document, share the whole page or select sections. DeepORG checks the underlying data for each reader when they open the shared work.</p>
    <div class="dx-links"><a class="dx-more" href="/agentic/sharing/">Share a conversation</a><a href="/documents/#share-sections">Share a document</a></div>
  </div>
</section>
