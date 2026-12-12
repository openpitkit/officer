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

/** One published cut of a video: its YouTube id and where the link starts. */
type Cut = {
  readonly id: string;
  /** Seconds from the start; absent when the link opens at the beginning. */
  readonly start?: number;
};

type Video = {
  /** The cut per panel language that has its own; English always has one. */
  readonly cuts: { readonly en: Cut } & Readonly<Partial<Record<string, Cut>>>;
  /** The panel languages the English cut carries published captions in. */
  readonly captions: readonly string[];
};

/**
 * Panel video guides on the OpenPit channel, for the wizard, the section
 * plaques and the guide buttons beside the controls they explain. Ids come from
 * the Officer video registry, the only list of published videos; each entry
 * names its registry row.
 */
export const VIDEOS = {
  /** "What is Officer" (`what-is-officer`). */
  intro: {
    cuts: {
      en: { id: "AILRFZbGxJs" },
      ru: { id: "JxCHImpsmc4" },
      "zh-CN": { id: "zMAwfEEA2oA" },
      es: { id: "-yPBdRiOjs0" },
      "pt-BR": { id: "rQ2xRUP4mtQ" },
    },
    captions: [],
  },
  /**
   * "Run Officer 0.1" (`quickstart-0-1`), from its chapter on connecting an
   * agent over MCP. The Spanish cut is left out until its chapter start is
   * known: the English chapter with Spanish captions lands on the right scene.
   */
  mcp: {
    cuts: {
      en: { id: "zq7a9xc0GD0", start: 121 },
      ru: { id: "n_AWcXqedV0", start: 136 },
    },
    captions: ["zh-CN", "es", "pt-BR"],
  },
  /** "Connect market data" (`connect-prices`). */
  prices: {
    cuts: {
      en: { id: "7nM26GUgtes" },
      ru: { id: "8iZq4OaV0TY" },
      es: { id: "ZW2b4hCLiXc" },
    },
    captions: ["zh-CN", "pt-BR"],
  },
  /** "Why Officer needs prices" (`why-prices`). */
  whyPrices: {
    cuts: { en: { id: "tsv2ABKFdSk" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Where your data lives" (`where-data-lives`). */
  whereDataLives: {
    cuts: { en: { id: "4q_1yB2SQqA" } },
    captions: [],
  },
  /** "Can an agent bypass the limits" (`can-agent-bypass`). */
  canAgentBypass: {
    cuts: { en: { id: "jxoP79byyGc" } },
    captions: [],
  },
  /** "Order size limit" (`order-size-limit`). */
  size: {
    cuts: {
      en: { id: "aXXWLLw3Jm0" },
      ru: { id: "HmK7fCvACjE" },
      es: { id: "D_6FDDzgSK8" },
    },
    captions: ["zh-CN", "pt-BR"],
  },
  /** "Order rate limit" (`order-rate-limit`). */
  rate: {
    cuts: {
      en: { id: "BpQoS5UUEsU" },
      ru: { id: "tILQ7UjSy7Q" },
      es: { id: "nFaBrgyjenY" },
    },
    captions: ["zh-CN", "pt-BR"],
  },
  /** "Stop on profit and loss" (`pnl-kill-switch`). */
  pnl: {
    cuts: {
      en: { id: "kkcir-NpZBA" },
      ru: { id: "XVVI18V3dqk" },
      es: { id: "nBQguXs8lic" },
    },
    captions: ["zh-CN", "pt-BR"],
  },
  /** "Stop everything right now" (`stop-now`). */
  stop: {
    cuts: {
      en: { id: "ateQ-i5k-o0" },
      ru: { id: "WcZLKGHFFGQ" },
      es: { id: "PQrGg_cDYX0" },
    },
    captions: ["zh-CN", "pt-BR"],
  },
  /** "Order review" (`order-review`). */
  orderReview: {
    cuts: { en: { id: "qE-WXp3Sz78" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Order review" (`order-review`), from its chapter "The order waits". */
  orderReviewWaits: {
    cuts: { en: { id: "qE-WXp3Sz78", start: 50 } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "New trading connections" (`new-trading-connections`). */
  newTradingConnections: {
    cuts: { en: { id: "d4NQ3fGXyww" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Paper trading first" (`paper-trading-first`). */
  paperTradingFirst: {
    cuts: {
      en: { id: "LgDSHpEeHpo" },
      ru: { id: "QpGpnPY63jM" },
      "zh-CN": { id: "FBkilwQH90w" },
      es: { id: "u_cZfqSJBqE" },
      "pt-BR": { id: "VvRa4EBL7jU" },
    },
    captions: [],
  },
  /** "Alpaca and Claude through Officer" (`alpaca-mcp`). */
  alpacaMcp: {
    cuts: { en: { id: "y6_4DJy2tUo" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "A Codex trading bot with limits" (`codex-trading`). */
  codexTrading: {
    cuts: { en: { id: "pEUH5cbitBo" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "A Cursor trading bot with limits" (`cursor-trading`). */
  cursorTrading: {
    cuts: { en: { id: "eqd5iH2yaiA" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Why Officer needs balances" (`why-balances`). */
  whyBalances: {
    cuts: {
      en: { id: "na6qjWOZodc" },
      ru: { id: "qOPaL-VOyAM" },
      es: { id: "vYG_beCi1Go" },
    },
    captions: ["zh-CN", "pt-BR"],
  },
  /** "Balances and cash movements" (`balances`). */
  balances: {
    cuts: {
      en: { id: "6Dv9wQnFnRM" },
      ru: { id: "BRz6M3O_3sU" },
      es: { id: "6NopWBreP7k" },
    },
    captions: ["zh-CN", "pt-BR"],
  },
  /** "Account groups" (`account-groups`). */
  groups: {
    cuts: {
      en: { id: "_zRQy5L4Luw" },
      ru: { id: "p885xVaJQkU" },
      es: { id: "GmLHCaiaKGo" },
    },
    captions: ["zh-CN", "pt-BR"],
  },
  /** "Set up your own account: currency, assets, prices, balances"
   *  (`own-account`). */
  ownAccount: {
    cuts: { en: { id: "fx9jv22hnTo" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Back up Officer and restore it: limits, history, keys" (`backup`). */
  backup: {
    cuts: { en: { id: "ZN20w--wTLs" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Choose what your AI trading agent may do" (`agent-permissions`). */
  agentPermissions: {
    cuts: { en: { id: "UvsQcjPGNFM" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "What happens when Officer sends your order" (`officer-sends`). */
  officerSends: {
    cuts: { en: { id: "5zx3HWvc64s" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Your bot is blocked by a missing quote: how to fix it"
   *  (`missing-quote`). */
  missingQuote: {
    cuts: { en: { id: "lHqosJbl7o8" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Count your bot's losses per day, not since the start"
   *  (`daily-loss-limit`). */
  dailyLossLimit: {
    cuts: { en: { id: "zoNADIad_Yw" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Connect your broker: keys, symbols, paper and live"
   *  (`connect-broker`). */
  connectBroker: {
    cuts: { en: { id: "akAtTsTZ0NA" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Make your bot ask before it trades" (`ask-first`). */
  askFirst: {
    cuts: { en: { id: "-aApzoTk6rQ" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Give each trading bot its own account" (`several-accounts`). */
  severalAccounts: {
    cuts: { en: { id: "MayhHm493Hs" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "How Officer tells you your bot needs you" (`alerts`). */
  alerts: {
    cuts: { en: { id: "f5MasXt-Jk0" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Report fills by hand when your broker is not connected"
   *  (`manual-fills`). */
  manualFills: {
    cuts: { en: { id: "5874cEsWcX0" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Change who can use your Officer: password, tokens, master key"
   *  (`change-access`). */
  changeAccess: {
    cuts: { en: { id: "LqAj3MTqJNc" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Stop your bot on a loss that is still open" (`open-loss-limit`). */
  openLossLimit: {
    cuts: { en: { id: "G9q7rIbymmk" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Set a short-selling limit for your AI trading agent"
   *  (`short-selling`). */
  shortSelling: {
    cuts: { en: { id: "cRCM9xx4ie0" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Why Pit Officer sets short-sale money aside" (`short-proceeds`). */
  shortProceeds: {
    cuts: { en: { id: "zmOdHn7y950" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Set a position limit for your AI trading agent" (`position-limit`). */
  positionLimit: {
    cuts: { en: { id: "RHCQykVJR7s" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Watch your AI trading agent before you limit it" (`track-only`). */
  trackOnly: {
    cuts: { en: { id: "TTkvPlnJoaw" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "How Pit Officer checks funds: choose one of four modes"
   *  (`funds-modes`). */
  fundsModes: {
    cuts: { en: { id: "xiwpyjI75vI" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "See what your AI trading agent changed, and why" (`audit-trail`). */
  auditTrail: {
    cuts: { en: { id: "CFhQnqE_3BE" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Pit Officer refuses an order your trading bot sends twice"
   *  (`duplicate-orders`). */
  duplicateOrders: {
    cuts: { en: { id: "igWxztWAtgk" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
  /** "Let your AI agent stop trading, but not restart it" (`agent-stop`). */
  agentStop: {
    cuts: { en: { id: "cy1OwOd23aU" } },
    captions: ["ru", "zh-CN", "es", "pt-BR"],
  },
} as const satisfies Record<string, Video>;

export type VideoKey = keyof typeof VIDEOS;

/**
 * The YouTube link for `language`: that language's own cut when it has one;
 * otherwise the English cut with captions on in `language` when it carries
 * them; otherwise the English cut as it is.
 */
export function videoUrl(key: VideoKey, language: string): string {
  const video: Video = VIDEOS[key];
  const own = video.cuts[language];
  const cut = own ?? video.cuts.en;
  const url = new URL("https://www.youtube.com/watch");
  url.searchParams.set("v", cut.id);
  if (cut.start !== undefined) {
    url.searchParams.set("t", `${cut.start}s`);
  }
  if (own === undefined && video.captions.includes(language)) {
    // The watch page honours the embed player's caption parameters.
    url.searchParams.set("cc_load_policy", "1");
    url.searchParams.set("cc_lang_pref", language);
  }
  return url.href;
}
