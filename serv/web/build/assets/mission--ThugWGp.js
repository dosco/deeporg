import{Hn as e,Qn as t,Ut as n,Zn as r,at as i,bt as a,er as o,ut as s}from"./index-DnmF6q4u.js";import{t as c}from"./GraphQLBlock-jgMfH7Vd.js";import{P,f,g}from"./agent-D2OWpX2i.js";var u=o(t(),1),p=r();function m({approval:e,account:t,decide:n,deciding:r,state:a}){let[o,s]=u.useState(null),{id:c,revision:f}=e.preview,g=a.status===`pending`;return u.useEffect(()=>{if(!g)return;let n=new AbortController;return P({action:`proposal`,id:c,revision:f,approval_id:e.id},n.signal,t).then(t=>{if(!n.signal.aborted){if(!e.hash||t.hash!==e.hash||t.before.id!==c||t.before.revision!==f||t.after.id!==c||t.after.revision!==f+1)throw Error(`stale`);s({title:t.before.title,changes:function(e,t){let n=[],r=(e,t,r)=>{JSON.stringify(t)!==JSON.stringify(r)&&n.push({name:e,a:t,b:r})};r(`Title`,e.title,t.title),r(`Reporting dates`,e.period,t.period);for(let n of[`blocks`,`definitions`]){let i=e=>new Map((e[n]||[]).map(e=>[e.id,e])),a=i(e),o=i(t);r(n===`blocks`?`Block order`:`Query order`,[...a.keys()],[...o.keys()]);for(let e of new Set([...a.keys(),...o.keys()]))r((n===`blocks`?`Block `:`Query `)+e,a.get(e),o.get(e))}return n}(t.before,t.after)})}}).catch(()=>{n.signal.aborted||s({unavailable:!0})}),()=>n.abort()},[t,e.hash,e.id,c,f,g]),g?p.jsxs(`section`,{"aria-label":`Document edit awaiting approval`,className:`grid min-w-0 gap-3 rounded-xl border bg-raised p-4 text-sm`,children:[p.jsxs(`h3`,{className:`font-semibold`,children:[`Review document edit · Revision `,f,` → `,f+1]}),o?o.unavailable?p.jsx(`p`,{role:`alert`,children:`This proposal is no longer available. Check the latest document and request a new edit.`}):p.jsxs(p.Fragment,{children:[p.jsx(`p`,{className:`break-words`,children:o.title}),o.changes.map(({name:e,a:t,b:n})=>p.jsxs(`div`,{className:`grid min-w-0 gap-1`,children:[p.jsx(`h4`,{className:`font-medium`,children:e}),[[t,`Before`],[n,`Proposed`]].map(([e,t])=>p.jsxs(`div`,{className:`min-w-0`,children:[p.jsx(`span`,{className:`text-xs text-muted-foreground`,children:t}),p.jsx(`pre`,{dir:`ltr`,className:`max-h-56 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted p-2 text-xs`,children:e===void 0?`Absent`:JSON.stringify(e,null,2).replace(/[\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g,e=>`\\u`+e.charCodeAt(0).toString(16).padStart(4,`0`))})]},t))]},e)),p.jsx(`p`,{children:`Approval saves this revision for everyone who can open the live document. Form actions require a separate submission.`})]}):p.jsx(`p`,{role:`status`,children:`Checking access and loading changes…`}),e.expires_at&&p.jsxs(`p`,{className:`text-xs text-muted-foreground`,children:[`Expires `,new Date(e.expires_at).toLocaleString()]}),p.jsxs(`div`,{className:`flex flex-wrap gap-2`,children:[p.jsx(i,{size:`sm`,disabled:!!r||!o?.changes?.length,onClick:()=>n(`approve`),children:`Approve edit`}),p.jsx(i,{size:`sm`,variant:`outline`,disabled:!!r,onClick:()=>n(`reject`),children:`Reject`})]}),a.error&&p.jsx(`p`,{role:`alert`,children:a.error})]}):p.jsx(`p`,{role:`status`,className:`text-sm`,children:a.status===`executed`?`Approved and saved document revision `+(f+1)+`.`:`Document edit `+a.status+`.`})}function h({approval:t,account:r,onDecided:i,onDecision:a}){let[o,P]=u.useState({status:`pending`,error:``,result:null,outcome:null}),[h,_]=u.useState(``);u.useEffect(()=>{if(a)return;let e=!1;return g(t.id,r).then(t=>{!e&&t?.status&&P({status:t.status,error:t.error||``,result:t.result||null,outcome:t.outcome||null})}).catch(()=>{}),()=>{e=!0}},[t.id,r,a]);async function v(e){_(e);try{let n=a?await a(e):await f(t.id,e,t.hash,r);P({status:n?.status||e,error:n?.error||``,result:n?.result||null}),await i?.()}catch(e){P(t=>({...t,error:e.message||`The decision failed.`}))}finally{_(``)}}let y=o.status===`pending`,b=t.preview||{};if(b.kind===`document`)return p.jsx(m,{approval:t,account:r,decide:v,deciding:h,state:o},JSON.stringify([r,t.id,t.hash]));let x=b.kind===`mcp`,S={installation:`Shared across all accounts`,account:`Shared in this account`,personal:`Your own connection`}[b.connection],C=Array.isArray(b.sample)?b.sample.slice(0,3):[],w=b.kind===`config`&&Array.isArray(b.change_summary)?b.change_summary.filter(e=>typeof e==`string`):[];return p.jsxs(`section`,{"aria-label":`Change awaiting approval`,className:`grid w-full gap-3 rounded-2xl bg-raised p-4 text-sm shadow-[0_0_0_1px_var(--border),var(--soft-shadow)]`,children:[p.jsxs(`div`,{className:`min-w-0`,children:[p.jsx(`p`,{className:`font-semibold first-letter:uppercase`,children:t.summary||`Change awaiting approval`}),p.jsx(`p`,{className:`mt-1 text-xs leading-5 text-muted-foreground`,children:x?`This sends a write to an external service. Check the destination, identity and arguments. The change may be irreversible.`:b.kind===`config`?`A configuration change, checked but not applied. Only an admin can approve it.`:b.available?`A trial run found ${b.rows??0} ${b.rows===1?`row`:`rows`} this would change.`:`Not previewed: ${b.reason||`this source cannot be tried safely`}.`}),w.length>0&&p.jsx(`ul`,{className:`mt-1 list-disc pl-4 text-xs leading-5 text-muted-foreground`,children:w.map((e,t)=>p.jsx(`li`,{children:e},t))})]}),t.expect&&p.jsxs(`p`,{className:`text-xs leading-5 text-muted-foreground`,children:[`Expected: `,t.expect,o.outcome?` — ${function(e){switch(e?.status){case`hit`:return`it did (measured ${e.value})`;case`miss`:return`it missed (measured ${e.value})`;case`error`:return`the check could not run`;case`pending`:case`checking`:return`checked once its window passes`;default:return``}}(o.outcome)}`:``]}),C.length>0&&p.jsx(`div`,{className:`grid gap-1 font-mono text-[0.6875rem] text-muted-foreground`,children:C.map((e,t)=>p.jsx(`p`,{className:`truncate`,title:JSON.stringify(e),children:JSON.stringify(e)},t))}),x?p.jsxs(`div`,{className:`grid min-w-0 gap-2 break-words`,children:[p.jsxs(`dl`,{className:`grid grid-cols-[6rem_minmax(0,1fr)] gap-2`,children:[p.jsx(`dt`,{children:`Server`}),p.jsx(`dd`,{className:`break-all`,children:b.server}),p.jsx(`dt`,{children:`Connection`}),p.jsx(`dd`,{children:S}),p.jsx(`dt`,{children:`Tool`}),p.jsx(`dd`,{className:`font-mono`,children:b.tool})]}),p.jsx(`p`,{className:`font-medium`,children:`Exact arguments`}),p.jsx(`pre`,{dir:`ltr`,className:`max-h-72 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-muted p-3`,children:b.arguments?.replace(/[\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g,e=>`\\u`+e.charCodeAt(0).toString(16).padStart(4,`0`))})]}):p.jsx(c,{value:t.query}),y?p.jsxs(`div`,{className:`flex flex-wrap items-center gap-3`,children:[p.jsxs(`div`,{className:`split-pill`,children:[p.jsxs(`button`,{type:`button`,className:`font-semibold text-brand`,disabled:!!h,onClick:()=>v(`approve`),children:[p.jsx(n,{"aria-hidden":`true`,className:`size-4`}),h===`approve`?`Applying…`:x?`Approve and send`:`Approve`]}),p.jsxs(`button`,{type:`button`,disabled:!!h,onClick:()=>v(`reject`),children:[p.jsx(e,{"aria-hidden":`true`,className:`size-4`}),`Reject`]})]}),t.expires_at&&p.jsxs(`span`,{className:`text-xs text-muted-foreground`,children:[`Expires `,function(e){let t=new Date(e);return Number.isNaN(t.getTime())?e:t.toLocaleString(void 0,{month:`short`,day:`numeric`,hour:`numeric`,minute:`2-digit`})}(t.expires_at)]})]}):p.jsx(`p`,{className:s(`text-xs`,o.status===`executed`?`text-success`:o.status===`failed`?`text-destructive`:`text-muted-foreground`),children:x&&o.status===`failed`?o.error||`Check the provider before retrying.`:x&&o.status===`approved`?`Approved. Check the provider if the result is unknown.`:d(o)}),y&&o.error&&p.jsx(`p`,{className:`text-xs text-destructive`,children:o.error})]})}function d({status:e,error:t}){switch(e){case`executed`:return`Approved and applied.`;case`failed`:return`Approved, but the change failed and nothing was applied${t?`: ${t}`:`.`}`;case`rejected`:return`Rejected. Nothing was changed.`;case`expired`:return`Expired. Nothing was changed.`;case`approved`:return`Approved. Applying…`;default:return e}}var _=[`Sunday`,`Monday`,`Tuesday`,`Wednesday`,`Thursday`,`Friday`,`Saturday`],v=`query MissionTasks {
  gj_task(order_by: { updated_at: desc }, limit: 100) {
    id goal status outcome snapshot_json verify_json verify_status verify_after
    verify_attempts owner_ref account_ref last_entry_at created_at updated_at closed_at
  }
}`,y=`query MissionTask($id: String!) {
  gj_task(where: { id: { eq: $id } }, limit: 1) {
    id goal status outcome snapshot_json verify_json verify_status verify_after
    verify_attempts owner_ref account_ref last_entry_at created_at updated_at closed_at
  }
}`,b=`query MissionTaskEntries($task_id: String!) {
  gj_task_entry(
    where: { task_id: { eq: $task_id } }
    order_by: { created_at: desc }
    limit: 100
  ) {
    id task_id origin body detail_json status trace_id watch_id owner_ref
    created_at updated_at
  }
}`,x=e=>`query MissionWatches {
  gj_watch(order_by: { updated_at: desc }, limit: 100) {
    id name task_id description query lifecycle status approval enabled last_fired_at
    last_error failure_count delivery_json schedule next_fire_at metric metric_state
    routine_thread_id evidence_json created_at updated_at ${e?`owner_ref`:``}
  }
  gj_watch_event(
    where: { seen: { eq: false } }
    order_by: { created_at: desc }
    limit: 100
  ) {
    id watch_id data_hash data_json data_truncated evidence_json delivery_status
    delivery_attempts delivery_json receipt_json enrichment_json seen seen_at
    snoozed_until created_at updated_at
  }
}`,S=`query MissionAnnotations {
  gj_artifacts(
    where: { kind: { eq: "annotation" } }
    order_by: { updated_at: desc }
    limit: 100
  ) {
    id kind target_ref content tier catalog_revision task_id author_ref approved_ref
    approved_at revision created_at updated_at
  }
}`,C=`id kind target_ref content tier catalog_revision task_id author_ref
  approved_ref approved_at revision created_at updated_at`;async function w(){return N(await a(v),`gj_task`)}async function T(e){return N(await a(y,{id:e}),`gj_task`)[0]||null}async function E(e){return N(await a(b,{task_id:e}),`gj_task_entry`)}async function D(e=!1){let t=await a(x(e));return{watches:t?.data?.gj_watch||[],events:t?.data?.gj_watch_event||[]}}async function O(){return N(await a(S),`gj_artifacts`)}async function k(e){return(await a(`mutation MissionMarkWatchEventSeen($id: String!) {
      gj_watch_event(where: { id: { eq: $id } }, update: { seen: true }) {
        id seen seen_at updated_at
      }
    }`,{id:e}))?.data?.gj_watch_event}async function A(e){return(await a(`mutation MissionApproveAnnotation($id: String!) {
      gj_artifacts(where: { id: { eq: $id } }, update: { tier: "approved" }) {
        ${C}
      }
    }`,{id:e}))?.data?.gj_artifacts}async function j(e){return(await a(`mutation MissionDemoteAnnotation($id: String!) {
      gj_artifacts(where: { id: { eq: $id } }, update: { tier: "observed" }) {
        ${C}
      }
    }`,{id:e}))?.data?.gj_artifacts}function M(e){return e?.kind===`graphql`&&/\b(unknown|unsupported|disabled|not (?:available|configured|found)|cannot query)\b/i.test(e.message||``)}function N(e,t){return e?.data?.[t]||[]}var l=`id name query schedule next_fire_at metric metric_state delivery_json status enabled last_error last_fired_at`;async function F({id:e,name:t,query:n,schedule:r,metric:i,prompt:a,profile:o}){let s={kind:`inbox`};return(a?.trim()||o)&&(s={kind:`agent`},a?.trim()&&(s.prompt=a.trim()),o&&(s.profile=o)),L(e,{name:t,query:n,schedule:r,metric:i,delivery_json:s})}function I(e,t,n){return L(null,{name:`Report `+e.capture,...n===`pause`&&{enabled:!1,status:`paused`},...n===`resume`&&{enabled:!0,status:`active`},schedule:t,delivery_json:{kind:`document`,report:e}})}async function L(e,t){return V((e?await a(`mutation MissionUpdateMetricWatch($id: String!, $input: gj_watchInput!) {
          gj_watch(where: { id: { eq: $id } }, update: $input) { ${l} }
        }`,{id:e,input:t}):await a(`mutation MissionCreateMetricWatch($input: gj_watchInput!) {
          gj_watch(insert: $input) { ${l} }
        }`,{input:t}))?.data?.gj_watch)}async function R(e,t){return V((await a(`mutation MissionSetWatchEnabled($id: String!, $enabled: Boolean!) {
      gj_watch(where: { id: { eq: $id } }, update: { enabled: $enabled }) { id enabled status }
    }`,{id:e,enabled:t}))?.data?.gj_watch)}async function z(e){await a(`mutation MissionDeleteWatch($id: String!) {
      gj_watch(delete: true, where: { id: { eq: $id } }) { id }
    }`,{id:e})}async function B(e){return(await a(e))?.data??null}function V(e){return Array.isArray(e)?e[0]||null:e||null}export{T as a,D as c,B as d,F as f,h as g,_ as h,O as i,M as l,R as m,z as n,E as o,I as p,j as r,w as s,A as t,k as u};