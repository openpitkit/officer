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

import { useCallback, useEffect } from "react";
import {
  act,
  render,
  renderHook,
  screen,
  waitFor,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { usePolling } from "@/api/usePolling";
import { deferred } from "@/test/deferred";

function PollingProbe({
  fetchSpy,
  value,
}: {
  fetchSpy: (value: string) => void;
  value: string;
}) {
  const fetcher = useCallback(async () => {
    fetchSpy(value);
    return value;
  }, [fetchSpy, value]);
  const { load } = usePolling(fetcher, 60000, value);
  return <span>{load.state === "ready" ? load.data : load.state}</span>;
}

function AbortProbe({ onAbort }: { onAbort: () => void }) {
  const fetcher = useCallback(
    (signal: AbortSignal) =>
      new Promise<string>(() => {
        signal.addEventListener("abort", onAbort);
      }),
    [onAbort],
  );
  usePolling(fetcher, 60000);
  return <span>mounted</span>;
}

function ReloadProbe({
  fetcher,
  enabled = true,
}: {
  fetcher: (signal: AbortSignal) => Promise<string>;
  enabled?: boolean;
}) {
  const { load, reload } = usePolling(fetcher, 60000, undefined, enabled);
  return (
    <>
      <span>{load.state === "ready" ? load.data : load.state}</span>
      <span>{load.error}</span>
      <button type="button" onClick={reload}>
        reload
      </button>
    </>
  );
}

function IdentityProbe({
  fetcher,
  onLoadChange,
}: {
  fetcher: (signal: AbortSignal) => Promise<string>;
  onLoadChange: () => void;
}) {
  const { load } = usePolling(fetcher, 60000);
  useEffect(onLoadChange, [load, onLoadChange]);
  return <span>{load.state === "ready" ? load.data : load.state}</span>;
}

describe("usePolling", () => {
  it("only requests an enabled catalog and aborts when access is removed", async () => {
    const fetcher = vi
      .fn<(signal: AbortSignal) => Promise<string>>()
      .mockResolvedValue("catalog");
    const view = render(<ReloadProbe fetcher={fetcher} enabled={false} />);
    await userEvent.click(screen.getByRole("button", { name: "reload" }));
    expect(fetcher).not.toHaveBeenCalled();
    view.rerender(<ReloadProbe fetcher={fetcher} />);
    expect(await screen.findByText("catalog")).toBeVisible();
    const signal = fetcher.mock.calls[0]?.[0];
    view.rerender(<ReloadProbe fetcher={fetcher} enabled={false} />);
    expect(signal?.aborted).toBe(true);
    expect(screen.queryByText("catalog")).not.toBeInTheDocument();
  });

  it("marks retained data stale and clears the error after recovery", async () => {
    vi.useFakeTimers();
    try {
      const fetcher = vi
        .fn<(signal: AbortSignal) => Promise<string>>()
        .mockResolvedValueOnce("first")
        .mockRejectedValueOnce(new Error("poll failed"))
        .mockResolvedValueOnce("recovered");

      await act(async () => {
        render(<ReloadProbe fetcher={fetcher} />);
      });
      expect(screen.getByText("first")).toBeInTheDocument();

      await act(() => vi.advanceTimersByTimeAsync(60000));
      expect(screen.getByText("first")).toBeInTheDocument();
      expect(screen.getByText("poll failed")).toBeInTheDocument();

      await act(() => vi.advanceTimersByTimeAsync(60000));
      expect(screen.getByText("recovered")).toBeInTheDocument();
      expect(screen.queryByText("poll failed")).not.toBeInTheDocument();
      expect(screen.queryByText("first")).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("does not notify load consumers for an unchanged passive failure", async () => {
    vi.useFakeTimers();
    try {
      const onLoadChange = vi.fn();
      const fetcher = vi
        .fn<(signal: AbortSignal) => Promise<string>>()
        .mockResolvedValueOnce("first")
        .mockRejectedValueOnce(new Error("poll failed"))
        .mockRejectedValueOnce(new Error("poll failed"));

      await act(async () => {
        render(<IdentityProbe fetcher={fetcher} onLoadChange={onLoadChange} />);
      });
      await act(() => vi.advanceTimersByTimeAsync(60000));
      const changesAfterFirstFailure = onLoadChange.mock.calls.length;

      await act(() => vi.advanceTimersByTimeAsync(60000));

      expect(onLoadChange).toHaveBeenCalledTimes(changesAfterFirstFailure);
    } finally {
      vi.useRealTimers();
    }
  });

  it("refetches immediately when the refresh key changes", async () => {
    const fetchSpy = vi.fn();
    const { rerender } = render(
      <PollingProbe fetchSpy={fetchSpy} value="first" />,
    );

    await waitFor(() => {
      expect(screen.getByText("first")).toBeInTheDocument();
    });
    expect(fetchSpy).toHaveBeenCalledTimes(1);

    rerender(<PollingProbe fetchSpy={fetchSpy} value="second" />);

    await waitFor(() => {
      expect(screen.getByText("second")).toBeInTheDocument();
    });
    expect(fetchSpy).toHaveBeenCalledTimes(2);
    expect(fetchSpy).toHaveBeenLastCalledWith("second");
  });

  it("aborts the in-flight request on unmount", () => {
    const onAbort = vi.fn();
    const { unmount } = render(<AbortProbe onAbort={onAbort} />);

    unmount();

    expect(onAbort).toHaveBeenCalledTimes(1);
  });

  it.each([false, true])(
    "publishes over an in-flight read with reload queued: %s",
    async (reloadQueued) => {
      const pending = deferred<string>();
      const refresh = deferred<string>();
      const fetcher = vi
        .fn<(signal: AbortSignal) => Promise<string>>()
        .mockReturnValueOnce(pending.promise)
        .mockReturnValueOnce(refresh.promise);
      const { result } = renderHook(() => usePolling(fetcher, 60000));
      const signal = fetcher.mock.calls[0]?.[0];

      act(() => {
        // Publish before the queued reload can start a manual read.
        if (reloadQueued) result.current.reload();
        result.current.publish("saved");
        expect(signal?.aborted).toBe(true);
      });
      expect(fetcher).toHaveBeenCalledTimes(2);
      expect(result.current.load).toEqual({
        state: "ready",
        data: "saved",
        error: null,
      });

      await act(async () => {
        refresh.reject(new Error("refresh failed"));
      });
      expect(result.current.load).toEqual({
        state: "ready",
        data: "saved",
        error: "refresh failed",
      });
    },
  );

  it.each(["background poll", "manual reload"])(
    "publishes without an error after a failed %s",
    async (read) => {
      vi.useFakeTimers();
      try {
        const first = deferred<string>();
        const fetcher = vi
          .fn<(signal: AbortSignal) => Promise<string>>()
          .mockReturnValueOnce(first.promise)
          .mockRejectedValueOnce(new Error("read failed"))
          .mockReturnValueOnce(deferred<string>().promise);
        const { result } = renderHook(() => usePolling(fetcher, 60000));
        await act(async () => first.resolve("first"));

        if (read === "background poll") {
          await act(() => vi.advanceTimersByTimeAsync(60000));
          expect(result.current.load).toEqual({
            state: "ready",
            data: "first",
            error: "read failed",
          });
        } else {
          await act(async () => result.current.reload());
          expect(result.current.load).toEqual({
            state: "error",
            data: null,
            error: "read failed",
          });
        }

        act(() => result.current.publish("saved"));
        expect(result.current.load).toEqual({
          state: "ready",
          data: "saved",
          error: null,
        });
      } finally {
        vi.useRealTimers();
      }
    },
  );

  it("applies each published change to the latest value and reads again", async () => {
    const fetcher = vi
      .fn<(signal: AbortSignal) => Promise<string>>()
      .mockResolvedValueOnce("a")
      .mockReturnValueOnce(deferred<string>().promise);
    const { result } = renderHook(() => usePolling(fetcher, 60000));
    await waitFor(() => expect(result.current.load.data).toBe("a"));

    act(() => {
      result.current.publish((data) => `${data}b`);
      result.current.publish((data) => `${data}c`);
    });
    expect(result.current.load).toEqual({
      state: "ready",
      data: "abc",
      error: null,
    });
    expect(fetcher).toHaveBeenCalledTimes(2);
  });

  it("keeps the stale mark of a published error until a read succeeds", async () => {
    const recovered = deferred<string>();
    const fetcher = vi
      .fn<(signal: AbortSignal) => Promise<string>>()
      .mockResolvedValueOnce("a")
      .mockReturnValueOnce(deferred<string>().promise)
      .mockReturnValueOnce(recovered.promise);
    const { result } = renderHook(() => usePolling(fetcher, 60000));
    await waitFor(() => expect(result.current.load.data).toBe("a"));

    act(() => result.current.publish((data) => data, "write failed"));
    expect(result.current.load).toEqual({
      state: "ready",
      data: "a",
      error: "write failed",
    });
    act(() => result.current.publish((data) => `${data}b`));
    expect(result.current.load).toEqual({
      state: "ready",
      data: "ab",
      error: "write failed",
    });

    await act(async () => recovered.resolve("read"));
    expect(result.current.load).toEqual({
      state: "ready",
      data: "read",
      error: null,
    });
  });

  it.each(["loading", "error"])(
    "only reads again for a change published over a value in the %s state",
    async (state) => {
      const first = deferred<string>();
      const again = deferred<string>();
      const fetcher = vi
        .fn<(signal: AbortSignal) => Promise<string>>()
        .mockReturnValueOnce(first.promise)
        .mockReturnValueOnce(again.promise);
      const { result } = renderHook(() => usePolling(fetcher, 60000));
      if (state === "error") {
        await act(async () => first.reject(new Error("read failed")));
      }
      const before = result.current.load;
      expect(before.state).toBe(state);

      const change = vi.fn((data: string) => data);
      act(() => result.current.publish(change, "write failed"));
      expect(change).not.toHaveBeenCalled();
      expect(result.current.load).toEqual(before);
      expect(fetcher).toHaveBeenCalledTimes(2);
      expect(fetcher.mock.calls[0]?.[0].aborted).toBe(true);

      await act(async () => again.resolve("read"));
      expect(result.current.load).toEqual({
        state: "ready",
        data: "read",
        error: null,
      });
    },
  );

  it("keeps ready data visible while a manual reload is in flight", async () => {
    const user = userEvent.setup();
    const first = deferred<string>();
    const second = deferred<string>();
    const fetcher = vi
      .fn<(signal: AbortSignal) => Promise<string>>()
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise);

    render(<ReloadProbe fetcher={fetcher} />);
    first.resolve("first");

    await waitFor(() => {
      expect(screen.getByText("first")).toBeInTheDocument();
    });

    await user.click(screen.getByRole("button", { name: "reload" }));

    await waitFor(() => {
      expect(fetcher).toHaveBeenCalledTimes(2);
    });
    expect(screen.getByText("first")).toBeInTheDocument();

    second.resolve("second");

    await waitFor(() => {
      expect(screen.getByText("second")).toBeInTheDocument();
    });
  });

  it("surfaces the error when a manual reload fails while ready", async () => {
    const user = userEvent.setup();
    const first = deferred<string>();
    const second = deferred<string>();
    const fetcher = vi
      .fn<(signal: AbortSignal) => Promise<string>>()
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise);

    render(<ReloadProbe fetcher={fetcher} />);
    first.resolve("first");

    await waitFor(() => {
      expect(screen.getByText("first")).toBeInTheDocument();
    });

    await user.click(screen.getByRole("button", { name: "reload" }));

    await waitFor(() => {
      expect(fetcher).toHaveBeenCalledTimes(2);
    });
    // Stale data stays visible while the reload is in flight.
    expect(screen.getByText("first")).toBeInTheDocument();

    second.reject(new Error("reload failed"));

    // A failed reload replaces the stale data with the error state instead of
    // silently retaining it.
    await waitFor(() => {
      expect(screen.getByText("error")).toBeInTheDocument();
    });
    expect(screen.queryByText("first")).not.toBeInTheDocument();
  });
});
