import React from "react";
import { Link } from "react-router-dom";
import { accountPage, openAccount } from "@/services/accounts";

export default function AccountLink({ account, to, children, ...props }) {
  return <Link {...props} to={accountPage(account, to)} onClick={(event) => {
    if (account && !event.defaultPrevented && !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey) {
      event.preventDefault();
      openAccount(account, to);
    }
  }}>{children}</Link>;
}
