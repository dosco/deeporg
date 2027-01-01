import React from "react";
import { useMutation, useQuery } from "@/lib/query";

import SignInPanel from "@/components/Layout/SignInPanel";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { recoverAccountInvite, visitAccountInvite } from "@/services/accountInvites";
import { fetchJSON } from "@/services/graphql";
import { signInState, signOut } from "@/services/session";
import { MIN_PASSWORD_LENGTH } from "./Setup";

const returnKey = "deeporg.accountInvite";
const attemptKey = "deeporg.accountInviteAttempt";

function inviteAttempt(value) {
  try {
    if (value === null) sessionStorage.removeItem(attemptKey);
    else if (value) sessionStorage.setItem(attemptKey, JSON.stringify(value));
    return JSON.parse(sessionStorage.getItem(attemptKey) || "null");
  } catch {
    return null;
  }
}

function storedToken(value) {
  try {
    if (value === "") sessionStorage.removeItem(returnKey);
    if (value) sessionStorage.setItem(returnKey, value);
    return value ?? sessionStorage.getItem(returnKey) ?? "";
  } catch {
    return value || "";
  }
}

export default function AccountInvite({ hash, onDone }) {
  const fromLink = new URLSearchParams(hash.slice(1)).get("token");
  const [token, setToken] = React.useState(() => fromLink || storedToken());
  // Scrubbing the fragment must keep an in-flight acceptance mounted.
  // Opening a different invitation starts a fresh attempt.
  if (fromLink && fromLink !== token) setToken(fromLink);
  return <InviteAcceptance key={token} token={token} onDone={onDone} />;
}

function InviteAcceptance({ token, onDone }) {
  const page = React.useId();
  const [attempt, setAttempt] = React.useState(() => !token || token === storedToken() ? inviteAttempt() : null);
  const [existingLogin, setExistingLogin] = React.useState(false);
  const [password, setPassword] = React.useState("");
  const [joining, setJoining] = React.useState(false);
  const [joinError, setJoinError] = React.useState(null);
  const busy = React.useRef(false);
  const alive = React.useRef(false);
  const finished = React.useRef(false);
  React.useEffect(() => {
    alive.current = true;
    if (token && token !== storedToken()) inviteAttempt(null);
    if (token) storedToken(token);
    return () => { alive.current = false; };
  }, [token]);
  const identity = useQuery({
    queryKey: ["account-invite-sign-in"],
    queryFn: () => fetchJSON("/api/v1/console/bootstrap", { account: "" }),
    retry: false,
  });
  const invitation = useQuery({
    // The token stays out of the shared query key and out of request URLs.
    queryKey: ["account-invite-preview", page],
    queryFn: () => visitAccountInvite(token, "preview"),
    enabled: Boolean(token),
    gcTime: 0,
    retry: false,
  });
  const recovery = useQuery({
    queryKey: ["account-invite-recovery", page, attempt?.invite_id],
    queryFn: ({ signal }) => recoverAccountInvite(attempt, signal),
    enabled: Boolean(attempt) && !joining && !finished.current,
    gcTime: 0,
    retry: false,
  });

  const complete = React.useCallback((account) => {
    if (!alive.current || finished.current) return;
    finished.current = true;
    storedToken("");
    inviteAttempt(null);
    onDone(account);
  }, [onDone]);

  React.useEffect(() => {
    if (recovery.data?.account_id) complete(recovery.data.account_id);
  }, [recovery.data, complete]);

  async function accept(newPassword) {
    if (busy.current || finished.current) return;
    busy.current = true;
    const { account_id, invite_id } = invitation.data || {};
    const target = account_id && invite_id ? { account_id, invite_id } : null;
    setJoining(true);
    setJoinError(null);
    setAttempt(null);
    if (target) {
      inviteAttempt(target);
      storedToken("");
      if (window.location.pathname === "/invite/account" && window.location.hash) {
        window.history.replaceState(window.history.state, "", window.location.pathname + window.location.search);
      }
    }
    try {
      const result = await visitAccountInvite(token, "accept", newPassword);
      if (typeof result?.account_id !== "string" || !/^[1-9][0-9]*$/.test(result.account_id) ||
          (target && result.account_id !== target.account_id)) {
        throw new Error("The server did not confirm which account you joined.");
      }
      complete(result.account_id);
    } catch (error) {
      if (!alive.current) return;
      // Recover only when the browser can't tell whether the write committed.
      if (target && (!error.status || error.status < 300 || error.status >= 500)) setAttempt(target);
      else inviteAttempt(null);
      setJoinError(error);
    } finally {
      busy.current = false;
      if (alive.current) {
        setJoining(false);
        setPassword("");
      }
    }
  }

  function refreshSignIn() {
    setPassword("");
    setJoinError(null);
    void identity.refetch();
    if (token) void invitation.refetch();
    if (attempt) void recovery.refetch();
  }

  const resetSignIn = useMutation({ mutationFn: signOut, onSuccess: refreshSignIn });

  const invite = invitation.data;
  const signIn = signInState(identity.data);
  const unavailable = !token || invitation.error || joinError?.status === 404;
  const checking = Boolean(attempt) && (recovery.isLoading || recovery.isFetching || recovery.data?.account_id);
  const signInToRecover = Boolean(attempt) && recovery.error?.status === 401 && !signIn.signedIn;
  React.useEffect(() => {
    if (!attempt && (invitation.error?.status === 404 || joinError?.status === 404)) storedToken("");
  }, [attempt, invitation.error, joinError]);

  return <main id="main-content" className="access-workspace access-setup ui-standalone gap-5">
    <h1 className="access-form-title">{invite ? "Join " + invite.account_name : "Account invitation"}</h1>
    {checking ? <p role="status">Checking whether you joined…</p> :
      signInToRecover ? <SignInPanel state={signIn} onChange={refreshSignIn}
        intro="Sign in to check whether you already joined." /> :
      attempt && recovery.error && recovery.error.status !== 404 ? <div className="grid gap-3">
        <p role="alert">We couldn’t check whether you joined. Check again when the connection is available.</p>
        <Button className="justify-self-start" type="button" onClick={() => recovery.refetch()}>Check again</Button>
      </div> :
      token && (identity.error?.status === 401 || invitation.error?.status === 401) ? <>
      <p role="alert" className="text-sm">Your previous sign-in has expired. Sign out to continue with this invitation.</p>
      <Button className="self-start" disabled={resetSignIn.isPending} onClick={() => resetSignIn.mutate()}>Sign out and continue</Button>
      {resetSignIn.error && <p role="alert" className="text-sm text-destructive">{resetSignIn.error.message}</p>}
    </> : unavailable ? <p role="alert" className="text-sm text-destructive">
      {invitation.error?.message || joinError?.message || "Open the invitation link sent by your account admin."}
    </p> : !invite || identity.isLoading ? <p role="status" className="text-sm text-muted-foreground">Checking your invitation…</p> : <>
      <p className="text-sm">This invitation is for <strong>{invite.email}</strong>, as {invite.role === "admin" ? "an account admin" : "a member"}.</p>
      {invite.can_accept ? <Button className="self-start" disabled={joining} onClick={() => accept()}>
        {joining ? "Joining…" : "Accept invitation"}
      </Button> : <>
        {invite.can_create_login && !existingLogin && <form className="access-form" onSubmit={(event) => { event.preventDefault(); void accept(password); }}>
          <input type="email" value={invite.email} readOnly hidden autoComplete="username" />
          <label className="grid gap-1.5 text-sm">Choose a password
            <Input type="password" value={password} onChange={(event) => setPassword(event.target.value)} autoComplete="new-password" minLength={MIN_PASSWORD_LENGTH} required />
            <span className="text-xs text-muted-foreground">At least {MIN_PASSWORD_LENGTH} characters.</span>
          </label>
          <Button className="justify-self-start" disabled={password.length < MIN_PASSWORD_LENGTH || joining}>Create login and join</Button>
        </form>}
        {invite.can_create_login && <Button variant="ghost" className="justify-self-start" onClick={() => {
          setPassword("");
          setExistingLogin(value => !value);
        }}>{existingLogin ? "Create a login instead" : "Use an existing login"}</Button>}
        {(!invite.can_create_login || existingLogin) && (identity.error ? <p role="alert">{identity.error.message}</p> : <SignInPanel state={signIn} onChange={refreshSignIn}
          intro="Sign in with the address on the invitation to join." />)}
        {signIn.signedIn && <p className="text-sm text-muted-foreground">Switch to the login for {invite.email} to accept.</p>}
      </>}
      {joinError && <p role="alert" className="text-sm text-destructive">{attempt && recovery.error?.status === 404 ?
        "No completed join was found. You can try accepting the invitation again." : joinError.message}</p>}
    </>}
  </main>;
}
