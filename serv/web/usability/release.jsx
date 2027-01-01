// Disposable test page. Data comes from the real permission handlers.
import React from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "@/app/router";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import AccessGrants from "@/components/Layout/AccessGrants";
import { preferredAccount, setActiveAccount } from "@/services/accounts";
import "@/index.css";

const account = preferredAccount();
setActiveAccount(account);
createRoot(document.getElementById("root")).render(
  <QueryClientProvider client={new QueryClient()}><BrowserRouter>
    <main className="ui-page"><h1>My access</h1>
      <AccessGrants url={"/api/v1/accounts/" + account + "/access/grants"} />
    </main>
  </BrowserRouter></QueryClientProvider>
);
