import React, { createContext, useContext, useId, useState } from "react";
import { X } from "@/components/icons";
import { cn } from "@/lib/utils";
import { Modal } from "./modal";

const SheetContext = createContext(null);

export function Sheet({ open, onOpenChange, children }) {
  const id = useId();
  const [local, setLocal] = useState(false);
  return (
    <SheetContext.Provider value={{ id, open: open ?? local, setOpen: onOpenChange ?? setLocal }}>
      {children}
    </SheetContext.Provider>
  );
}

export function SheetTrigger({ as: Component = "button", ...props }) {
  const { id, open, setOpen } = useContext(SheetContext);
  return <Component type="button" aria-haspopup="dialog" aria-expanded={open} aria-controls={open ? id : undefined}
    onClick={() => setOpen(true)} {...props} />;
}

const sides = {
  top: "inset-x-3 top-3",
  bottom: "inset-x-3 bottom-3",
  left: "inset-y-3 left-3 ui-sheet-side",
  right: "inset-y-3 right-3 ui-sheet-side",
};

export function SheetContent({ side = "right", className, children, ...props }) {
  const { id, open, setOpen } = useContext(SheetContext);
  if (!open) return null;
  const close = () => setOpen(false);
  return (
    <Modal id={id} onDismiss={close} aria-labelledby={id + "-title"} aria-describedby={id + "-description"} {...props}>
      <div className={cn("ui-sheet", sides[side], className)}>
        {children}
        <button type="button" onClick={close} className="absolute right-4 top-4 flex size-8 items-center justify-center rounded-full opacity-80 transition hover:bg-accent hover:opacity-100 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring">
          <X className="size-4" />
          <span className="sr-only">Close</span>
        </button>
      </div>
    </Modal>
  );
}

export function SheetHeader({ className, ...props }) {
  return <div className={cn("grid gap-1.5 text-left", className)} {...props} />;
}

export function SheetTitle({ className, ...props }) {
  const { id } = useContext(SheetContext);
  return <h2 id={id + "-title"} className={cn("ui-sheet-title", className)} {...props} />;
}

export function SheetDescription({ className, ...props }) {
  const { id } = useContext(SheetContext);
  return <p id={id + "-description"} className={cn("ui-sheet-description", className)} {...props} />;
}
