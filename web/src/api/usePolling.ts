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

import { useCallback, useEffect, useRef, useState } from "react";

/** Async load lifecycle for a value of type T. */
export type LoadState<T> =
  | { state: "loading"; data: null; error: null }
  | { state: "ready"; data: T; error: string | null }
  | { state: "error"; data: null; error: string };

export interface PollingResult<T> {
  load: LoadState<T>;
  /** Re-fetch now, keeping ready data visible while the request is in flight. */
  reload: () => void;
}

/**
 * Puts the outcome of a write into the polled value. A read in flight, which
 * may be older than the write, is dropped, and a background read starts: if it
 * fails, the value stays with a stale mark.
 */
export interface Publish<T> {
  /** The write answered with the whole value: it is current as it stands. */
  (data: T): void;
  /**
   * The write concerned a part of the value: `change` gets the latest one and
   * returns the next. The rest is not confirmed by it, so a stale mark stays
   * until a read succeeds, and `error` sets one. A value that is not ready is
   * left as it is and only read again.
   */
  (change: (data: T) => T, error?: string): void;
}

const waitingForData = { state: "loading", data: null, error: null } as const;

/**
 * Fetch `fetcher` on mount and then on a fixed interval, exposing
 * loading / ready / error states. The fetcher must accept an AbortSignal so an
 * unmount or re-fetch cancels the in-flight request. Re-fetches keep the last
 * good data visible, so mounted children do not lose local draft state.
 * Disabling the poll aborts its request and hides any previously loaded data.
 */
export function usePolling<T>(
  fetcher: (signal: AbortSignal) => Promise<T>,
  intervalMs = 5000,
  refreshKey: unknown = undefined,
  enabled = true,
): PollingResult<T> & { publish: Publish<T> } {
  const [load, setLoad] = useState<LoadState<T>>(waitingForData);
  const [nonce, setNonce] = useState(0);

  // Hold the latest fetcher so the polling effect does not restart when an
  // inline closure identity changes between renders. The render-phase write
  // is intentional: the running interval must call the current fetcher
  // without re-subscribing, so the ref cannot lag behind in an effect.
  const fetcherRef = useRef(fetcher);
  // eslint-disable-next-line react-hooks/refs
  fetcherRef.current = fetcher;

  // Set by reload() and consumed by the next run so a failed manual reload
  // surfaces the error even from ready state, while a failed background poll
  // keeps the last good data. A ref (not state) so the running interval reads
  // the flag without re-subscribing the effect.
  const reloadRequestedRef = useRef(false);
  const request = useRef<AbortController | null>(null);

  const reload = useCallback(() => {
    if (!enabled) return;
    reloadRequestedRef.current = true;
    setLoad((prev) =>
      prev.state === "ready"
        ? prev
        : { state: "loading", data: null, error: null },
    );
    setNonce((n) => n + 1);
  }, [enabled]);

  useEffect(() => {
    if (!enabled) return;
    let active = true;

    const run = () => {
      request.current?.abort();
      // Capture this run's controller locally so a late rejection checks its
      // own signal, not a controller a later run has since replaced.
      const controller = new AbortController();
      request.current = controller;
      // Consume the reload flag for this run: a failed manual reload must
      // surface the error even from ready state, unlike a background poll.
      const reloadRun = reloadRequestedRef.current;
      reloadRequestedRef.current = false;
      fetcherRef
        .current(controller.signal)
        .then((data) => {
          if (active && !controller.signal.aborted) {
            setLoad({ state: "ready", data, error: null });
          }
        })
        .catch((err: unknown) => {
          if (!active || controller.signal.aborted) {
            return;
          }
          const message = err instanceof Error ? err.message : String(err);
          setLoad((prev) =>
            // Surface the error when nothing has loaded yet or the operator
            // asked for a fresh reload; keep prior data only on a passive
            // background poll failure so drafts survive a transient blip.
            prev.state === "ready" && !reloadRun
              ? prev.error === message
                ? prev
                : { ...prev, error: message }
              : { state: "error", data: null, error: message },
          );
        });
    };

    run();
    const timer = window.setInterval(run, intervalMs);

    return () => {
      active = false;
      request.current?.abort();
      window.clearInterval(timer);
    };
  }, [nonce, intervalMs, refreshKey, enabled]);

  // A whole value replaces even a failed manual read. Restart the poll as a
  // background refresh so the new data survives a transient failure.
  const publish: Publish<T> = useCallback(
    (next: T | ((data: T) => T), error?: string) => {
      request.current?.abort();
      reloadRequestedRef.current = false;
      if (typeof next === "function") {
        const change = next as (data: T) => T;
        setLoad((prev) =>
          prev.state === "ready"
            ? {
                state: "ready",
                data: change(prev.data),
                error: error ?? prev.error,
              }
            : prev,
        );
      } else {
        setLoad({ state: "ready", data: next, error: null });
      }
      setNonce((n) => n + 1);
    },
    [],
  );

  return { load: enabled ? load : waitingForData, reload, publish };
}
