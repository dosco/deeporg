import React from "react";
import { Link } from "@/app/router";
import { accountPage } from "@/services/accounts";

export default function AccountLink({ account, to, children, ...props }) {
  // A different account needs a fresh bootstrap, even when opening a new tab.
  if (account) return <a {...props} href={accountPage(account, to)}>{children}</a>;
  return <Link {...props} to={to}>{children}</Link>;
}
