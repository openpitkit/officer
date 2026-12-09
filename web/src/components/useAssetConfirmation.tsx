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

import { useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  ApiError,
  type MissingAccountPolicy,
  type MissingAssetPolicy,
} from "@/framework";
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

interface PendingRegistration {
  title: string;
  description: string;
  confirmLabel: string;
  retry: () => void;
  cancel?: () => void;
}

/** Bind consent to the exact rejected write, never to the next edited draft. */
export function useAssetConfirmation(snapshot?: string) {
  const { t } = useTranslation();
  const [pending, setPending] = useState<PendingRegistration | null>(null);
  const generation = useRef(0);
  useLayoutEffect(() => {
    return () => {
      generation.current += 1;
      setPending(null);
    };
  }, [snapshot]);

  function begin() {
    const request = ++generation.current;
    return () => generation.current === request;
  }

  function prompt(codes: string[], retry: () => void, cancel?: () => void) {
    setPending({
      title: t("missingAssetConfirm.title"),
      description:
        codes.length === 1
          ? t("missingAssetConfirm.description", { asset: codes[0] })
          : t("missingAssetConfirm.multiple", { assets: codes.join(", ") }),
      confirmLabel:
        codes.length === 1
          ? t("missingAssetConfirm.confirm")
          : t("missingAssetConfirm.confirmMultiple"),
      retry,
      cancel,
    });
  }

  function confirm(codes: string[]) {
    return new Promise<boolean>((resolve) => {
      prompt(
        codes,
        () => resolve(true),
        () => resolve(false),
      );
    });
  }

  function ask(error: unknown, asset: string, retry: () => void) {
    if (
      !(error instanceof ApiError) ||
      error.code !== "asset_missing" ||
      !asset ||
      error.asset !== asset
    )
      return false;
    prompt([asset], retry);
    return true;
  }

  function askWrite(
    error: unknown,
    account: string,
    asset: string,
    missingAccount: MissingAccountPolicy,
    missingAsset: MissingAssetPolicy,
    retry: (account: MissingAccountPolicy, asset: MissingAssetPolicy) => void,
    ns: "policies" | "positions",
  ) {
    if (
      missingAsset === "reject" &&
      ask(error, asset, () => retry(missingAccount, "create"))
    )
      return true;
    if (
      missingAccount !== "reject" ||
      !account ||
      !(error instanceof ApiError) ||
      error.code !== "account_missing" ||
      error.account !== account
    )
      return false;
    setPending({
      title: t("missingAccountConfirm.title", { ns }),
      description: t("missingAccountConfirm.description", { ns, account }),
      confirmLabel: t("missingAccountConfirm.confirm", { ns }),
      retry: () => retry("create", missingAsset),
    });
    return true;
  }

  async function instrument(
    pair: { baseAsset: string; quoteAsset: string },
    save: (policy: MissingAssetPolicy) => Promise<unknown>,
  ) {
    try {
      await save("reject");
    } catch (error) {
      const codes = [pair.baseAsset.trim(), pair.quoteAsset.trim()];
      if (
        !(error instanceof ApiError) ||
        error.code !== "asset_missing" ||
        !error.asset ||
        !codes.includes(error.asset)
      )
        throw error;
      if (!(await confirm(codes))) return false;
      await save("create");
    }
    return true;
  }

  const dialog = pending && (
    <AlertDialog
      open
      onOpenChange={(open) => {
        if (!open) {
          pending.cancel?.();
          setPending(null);
        }
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{pending.title}</AlertDialogTitle>
          <AlertDialogDescription>{pending.description}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("actions.cancel")}</AlertDialogCancel>
          <AlertDialogAction onClick={pending.retry}>
            {pending.confirmLabel}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
  return { ask, askWrite, begin, confirm, instrument, dialog };
}
