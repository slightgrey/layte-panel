import { Check, Copy } from "lucide-react";
import { useState } from "react";
import { Button } from "@/components/ui/button";

/** Copies text to the clipboard. `compact` shows only an icon. */
export function CopyButton({ text, compact = false }: { text: string; compact?: boolean }) {
  const [done, setDone] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setDone(true);
      setTimeout(() => setDone(false), 1500);
    } catch {
      // no clipboard (e.g. plain HTTP): the text is shown, select it by hand
    }
  };
  if (compact) {
    return (
      <Button size="icon" variant="ghost" className="size-7 [&_svg]:size-3.5" onClick={copy} aria-label={done ? "Copied" : `Copy ${text}`} title={done ? "Copied" : "Copy"}>
        {done ? <Check /> : <Copy />}
      </Button>
    );
  }
  return (
    <Button size="sm" variant="ghost" onClick={copy}>
      <Copy /> {done ? "Copied" : "Copy"}
    </Button>
  );
}
