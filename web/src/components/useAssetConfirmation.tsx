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

import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError } from "@/framework";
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
  asset: string;
  retry: () => void;
}

/** Bind consent to the exact rejected write, never to the next edited draft. */
export function useAssetConfirmation() {
  const { t } = useTranslation();
  const [pending, setPending] = useState<PendingRegistration | null>(null);
  function ask(error: unknown, asset: string, retry: () => void) {
    if (
      !(error instanceof ApiError) ||
      error.code !== "asset_missing" ||
      !asset ||
      error.asset !== asset
    )
      return false;
    setPending({ asset, retry });
    return true;
  }
  const dialog = pending && (
    <AlertDialog
      open
      onOpenChange={(open) => {
        if (!open) setPending(null);
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("missingAssetConfirm.title")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("missingAssetConfirm.description", { asset: pending.asset })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("actions.cancel")}</AlertDialogCancel>
          <AlertDialogAction onClick={pending.retry}>
            {t("missingAssetConfirm.confirm")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
  return { ask, dialog };
}
