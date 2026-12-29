import React, { createContext, useContext, useId, useState } from "react";
import { X } from "@/components/icons";
import { cn } from "@/lib/utils";
import { Button } from "./button";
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
        <Button type="button" variant="ghost" size="icon" onClick={close} className="absolute end-3 top-3 opacity-80 hover:opacity-100">
          <X className="size-4" />
          <span className="sr-only">Close</span>
        </Button>
      </div>
    </Modal>
  );
}

export function SheetHeader({ className, ...props }) {
  return <div className={cn("grid min-w-0 gap-1.5 pr-10 text-left [overflow-wrap:anywhere]", className)} {...props} />;
}

export function SheetTitle({ className, ...props }) {
  const { id } = useContext(SheetContext);
  return <h2 id={id + "-title"} className={cn("ui-sheet-title", className)} {...props} />;
}

export function SheetDescription({ className, ...props }) {
  const { id } = useContext(SheetContext);
  return <p id={id + "-description"} className={cn("ui-sheet-description", className)} {...props} />;
}
