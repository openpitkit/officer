// Copyright The Pit Project Owners. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// Please see https://officer.openpit.dev and the OWNERS file for details.

import { useState, type ReactNode } from "react";
import { Trash2 } from "lucide-react";

import type { ApiErrorDependent } from "@/api/types";
import { ErrorBanner } from "@/components/PageStates";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { ApiError } from "@/framework/api/createApiClient";

/** Caller-supplied content and operation for a delete confirmation. */
export interface DependentsDeleteDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Called after a successful delete requests that the dialog close. */
  onDone: () => void;
  title: ReactNode;
  description: ReactNode;
  /** Optional content below the description, such as a trading warning. */
  header?: ReactNode;
  cancelLabel: string;
  submitLabel: string;
  forceSubmitLabel: string;
  dependentsTitle: string;
  dependentLabel: (kind: string) => string;
  /** Enables a force retry after the API reports dependents. */
  allowForce: boolean;
  /** Deletes the target or rejects with an ApiError for known dependents. */
  onDelete: (force: boolean) => Promise<void>;
}

/** Confirms deletion and lists any dependents reported by the API. */
export function DependentsDeleteDialog({
  open,
  onOpenChange,
  onDone,
  title,
  description,
  header,
  cancelLabel,
  submitLabel,
  forceSubmitLabel,
  dependentsTitle,
  dependentLabel,
  allowForce,
  onDelete,
}: DependentsDeleteDialogProps) {
  const [error, setError] = useState<string | null>(null);
  const [dependents, setDependents] = useState<ApiErrorDependent[]>([]);
  const [busy, setBusy] = useState(false);

  const changeOpen = (next: boolean) => {
    if (!next) {
      setError(null);
      setDependents([]);
    }
    onOpenChange(next);
  };

  const submit = async (force: boolean) => {
    setBusy(true);
    setError(null);
    try {
      await onDelete(force);
      changeOpen(false);
      onDone();
    } catch (err) {
      if (err instanceof ApiError && err.code === "has_dependents") {
        setDependents(err.dependents ?? []);
        setError(null);
      } else {
        setError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setBusy(false);
    }
  };

  const hasDependents = dependents.length > 0;

  return (
    <AlertDialog
      open={open}
      onOpenChange={(next) => {
        if (!busy) changeOpen(next);
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription>{description}</AlertDialogDescription>
          {header}
        </AlertDialogHeader>
        {hasDependents && (
          <div className="rounded-card border border-[var(--danger)] bg-[var(--danger-dim)] p-3 text-xs">
            <p className="font-medium text-[var(--danger)]">
              {dependentsTitle}
            </p>
            <ul className="mt-2 flex flex-col gap-y-1">
              {dependents.map((dep) => (
                <li key={dep.kind} className="flex justify-between gap-4">
                  <span>{dependentLabel(dep.kind)}</span>
                  <span className="nums">{dep.count}</span>
                </li>
              ))}
            </ul>
          </div>
        )}
        {error && (
          <ErrorBanner message={error} onDismiss={() => setError(null)} />
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>{cancelLabel}</AlertDialogCancel>
          {(!hasDependents || allowForce) && (
            <AlertDialogAction
              onClick={(event) => {
                event.preventDefault();
                void submit(hasDependents);
              }}
              disabled={busy}
              className="border-[var(--danger)] bg-[var(--danger)] text-bg hover:border-[var(--danger)] hover:bg-[var(--danger)]"
            >
              <Trash2 className="h-3.5 w-3.5" />
              {hasDependents ? forceSubmitLabel : submitLabel}
            </AlertDialogAction>
          )}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
