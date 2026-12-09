import React from "react";
import * as ReactDOM from "react-dom/client";
import App from "./App";
// Google Sans Flex and Google Sans Code (SIL Open Font Licence) ship inside the
// console, weight axis only, so nothing is fetched at runtime.
import "@fontsource-variable/google-sans-flex/wght.css";
import "@fontsource-variable/google-sans-code/wght.css";
import "./index.css";

const root = ReactDOM.createRoot(document.getElementById("root"));
root.render(
  <React.StrictMode>
    <App />
  </React.StrictMode>
);
