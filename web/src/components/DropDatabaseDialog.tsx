import { type FormEvent, useState } from "react";
import { useDropDatabase } from "@/api/databases";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Notice } from "@/components/ui/notice";
import { FormError } from "@/pages/AuthShell";

/** Drop a database after typing its name. `warning` is shown first. */
export function DropDatabaseDialog({ name, open, onClose, warning }: { name: string; open: boolean; onClose: () => void; warning?: string }) {
  const drop = useDropDatabase();
  const [confirm, setConfirm] = useState("");
  return (
    <Dialog open={open} onClose={onClose} title={`Drop ${name}`}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(e: FormEvent) => {
          e.preventDefault();
          drop.mutate({ name, confirm }, { onSuccess: onClose });
        }}
      >
        {warning && <Notice>{warning}</Notice>}
        <p className="text-sm text-muted-foreground">Deletes the database, all its tables and its user. This can't be undone.</p>
        <Field label={`Type ${name} to confirm`} htmlFor={`drop-${name}`}>
          <Input id={`drop-${name}`} autoComplete="off" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
        </Field>
        <FormError message={drop.error?.message} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" className="bg-destructive hover:bg-destructive/90" disabled={confirm !== name || drop.isPending}>
            Drop database
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
