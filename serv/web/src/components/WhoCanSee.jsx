import React from "react";
import { Eye, X } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Modal } from "@/components/ui/modal";

const title = "Who can see this?";
const reasons = {
  message: "People who were in this conversation when the message was sent and still have access can read it.",
  bot: "Each reader needs access to this conversation, the bot and the data behind its answer. Private replies stay with the person who asked.",
  private: "This reply and your follow-up questions stay in your private chat with the bot.",
  section: "People need access to this section and its data. Live values can differ by reader. Saved reports are shared separately.",
  report: "This saved report has its own audience. Readers need access to the data it contains.",
};

// Resolve on demand. A closed dialog retains no names. The caller keys the
// control by grant or audience so an older request cannot populate a new view.
export function WhoCanSee({ load, showLabel = false, privateReply = false }) {
  const [open, setOpen] = React.useState(false);
  const label = React.useId();
  const close = () => setOpen(false);
  return <>
    <Button type="button" size="sm" variant="ghost" aria-label={title} title={title}
      aria-haspopup="dialog" className="text-muted-foreground" onClick={() => setOpen(true)}>
      <Eye size={15} aria-hidden="true" />{showLabel && title}
    </Button>
    {open && <Modal onDismiss={close} aria-labelledby={label}>
      <div className="grid size-full place-items-center p-4 pointer-events-none">
        <div className="pointer-events-auto max-h-[calc(100dvh-2rem)] w-full max-w-sm space-y-3 overflow-y-auto rounded-xl border bg-background p-4 text-left text-sm font-normal shadow-lg">
          <div className="flex items-center justify-between gap-2">
            <h2 className="font-semibold" id={label}>{title}</h2>
            <Button type="button" size="sm" variant="ghost" aria-label="Close" onClick={close}><X size={16} /></Button>
          </div>
          {privateReply ? <><p className="font-medium">Only you</p><p>{reasons.private}</p></> : <Readers load={load} />}
        </div>
      </div>
    </Modal>}
  </>;
}

function Readers({ load }) {
  const [result, setResult] = React.useState(null);
  const request = React.useRef(load);
  const [attempt, retry] = React.useReducer(n => n + 1, 0);
  React.useEffect(() => {
    let controller;
    const check = async () => {
      controller?.abort();
      controller = new AbortController();
      const { signal } = controller;
      try {
        const data = await request.current(signal);
        if (!signal.aborted) setResult(Object.hasOwn(reasons, data?.scope) ? data : false);
      } catch {
        if (!signal.aborted) setResult(false);
      }
    };
    const resume = () => {
      if (document.hidden) {
        controller?.abort();
        setResult(null);
      } else {
        void check();
      }
    };
    setResult(null);
    void check();
    const timer = setInterval(resume, 15000);
    document.addEventListener("visibilitychange", resume);
    return () => {
      controller?.abort();
      clearInterval(timer);
      document.removeEventListener("visibilitychange", resume);
    };
  }, [attempt]);
  if (result === null) return <p role="status">Checking access…</p>;
  if (!result) return <div role="alert">Couldn’t verify access. <Button type="button" size="sm" variant="outline" onClick={retry}>Try again</Button></div>;
  return <>
    {result.people?.length ? <>
      <p className="text-xs text-muted-foreground">Verified readers right now</p>
      <ul className="max-h-[40dvh] divide-y overflow-auto">
        {result.people.map(person => <li key={person.id} className="break-words py-1.5 font-medium">{person.name}</li>)}
      </ul>
    </> : <p>You have access. Only the document owner can see the full list.</p>}
    <p className="text-muted-foreground">{reasons[result.scope]}</p>
  </>;
}
