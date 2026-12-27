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
