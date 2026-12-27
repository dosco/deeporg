import React from "react";
import { useMutation, useQuery } from "@tanstack/react-query";

import SignInPanel from "@/components/Layout/SignInPanel";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { visitAccountInvite } from "@/services/accountInvites";
import { fetchJSON } from "@/services/graphql";
import { signInState, signOut } from "@/services/session";
import { MIN_PASSWORD_LENGTH } from "./Setup";

const returnKey = "deeporg.accountInvite";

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
  const page = React.useId();
  const [token] = React.useState(() => new URLSearchParams(hash.slice(1)).get("token") || storedToken());
  React.useEffect(() => {
    if (token) storedToken(token);
  }, [token]);
  const [password, setPassword] = React.useState("");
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
  const accept = useMutation({
    mutationFn: (newPassword) => visitAccountInvite(token, "accept", newPassword),
    onSuccess: (result) => {
      storedToken("");
      onDone(result.account_id);
    },
  });

  function refreshSignIn() {
    setPassword("");
    accept.reset();
    void identity.refetch();
    void invitation.refetch();
  }

  const resetSignIn = useMutation({ mutationFn: signOut, onSuccess: refreshSignIn });

  const invite = invitation.data;
  const signIn = signInState(identity.data);
  const unavailable = !token || invitation.error || accept.error?.status === 404;
  React.useEffect(() => {
    if (invitation.error?.status === 404 || accept.error?.status === 404) storedToken("");
  }, [invitation.error, accept.error]);

  return <main id="main-content" className="mx-auto flex min-h-dvh w-full max-w-md flex-col justify-center gap-4 px-6 py-12">
    <h1 className="text-2xl font-bold">{invite ? "Join " + invite.account_name : "Account invitation"}</h1>
    {token && (identity.error?.status === 401 || invitation.error?.status === 401) ? <>
      <p role="alert" className="text-sm">Your previous sign-in has expired. Sign out to continue with this invitation.</p>
      <Button className="self-start" disabled={resetSignIn.isPending} onClick={() => resetSignIn.mutate()}>Sign out and continue</Button>
      {resetSignIn.error && <p role="alert" className="text-sm text-destructive">{resetSignIn.error.message}</p>}
    </> : unavailable ? <p role="alert" className="text-sm text-destructive">
      {invitation.error?.message || accept.error?.message || "Open the invitation link sent by your account admin."}
    </p> : !invite || identity.isLoading ? <p role="status" className="text-sm text-muted-foreground">Checking your invitation…</p> : <>
      <p className="text-sm">This invitation is for <strong>{invite.email}</strong>, as {invite.role === "admin" ? "an account admin" : "a member"}.</p>
      {invite.can_accept ? <Button className="self-start" disabled={accept.isPending} onClick={() => accept.mutate()}>
        {accept.isPending ? "Joining…" : "Accept invitation"}
      </Button> : <>
        {invite.can_create_login && <form className="grid gap-3" onSubmit={(event) => { event.preventDefault(); accept.mutate(password); }}>
          <input type="email" value={invite.email} readOnly hidden autoComplete="username" />
          <label className="grid gap-1.5 text-sm">Choose a password
            <Input type="password" value={password} onChange={(event) => setPassword(event.target.value)} autoComplete="new-password" minLength={MIN_PASSWORD_LENGTH} required />
            <span className="text-xs text-muted-foreground">At least {MIN_PASSWORD_LENGTH} characters.</span>
          </label>
          <Button className="justify-self-start" disabled={password.length < MIN_PASSWORD_LENGTH || accept.isPending}>Create login and join</Button>
        </form>}
        {identity.error ? <p role="alert">{identity.error.message}</p> : <SignInPanel state={signIn} onChange={refreshSignIn}
          intro={invite.can_create_login ? "Already have a DeepORG login? Sign in to join." : "Sign in with the address on the invitation to join."} />}
        {signIn.signedIn && <p className="text-sm text-muted-foreground">Switch to the login for {invite.email} to accept.</p>}
      </>}
      {accept.error && <p role="alert" className="text-sm text-destructive">{accept.error.message}</p>}
    </>}
  </main>;
}
