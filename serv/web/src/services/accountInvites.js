import { fetchJSON } from "./graphql";

const json = { "Content-Type": "application/json" };
const accountInvitesURL = (account) => "/api/v1/accounts/" + account + "/account-invites";

export function listAccountInvites(account) {
  return fetchJSON(accountInvitesURL(account));
}

export function issueAccountInvite(account, invite) {
  return fetchJSON(accountInvitesURL(account), {
    method: "POST", headers: json, body: JSON.stringify(invite),
  });
}

export function previewAccountInvite(account, invite) {
  return fetchJSON(accountInvitesURL(account) + "/preview", {
    method: "POST", headers: json, body: JSON.stringify(invite),
  });
}

export function confirmAccountInvite(account, invite) {
  const { email, role, label_id, team_id, comment, version, review } = invite;
  return fetchJSON(accountInvitesURL(account) + "/confirm", {
    method: "POST", headers: json,
    body: JSON.stringify({ email, role, label_id, team_id, comment, version, review }),
  });
}

export function revokeAccountInvite(account, id, comment) {
  return fetchJSON(accountInvitesURL(account) + "?id=" + encodeURIComponent(id), {
    method: "DELETE", headers: json, body: JSON.stringify({ comment }),
  });
}

export function visitAccountInvite(token, action, password) {
  return fetchJSON("/api/v1/account-invite", {
    method: "POST", headers: json, body: JSON.stringify({ action, token, password }),
  });
}

export function recoverAccountInvite({ account_id, invite_id }, signal) {
  return fetchJSON("/api/v1/account-invite", {
    method: "POST", headers: json, body: JSON.stringify({ action: "recover", account_id, invite_id }), signal,
  });
}
