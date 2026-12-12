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

import { afterEach, describe, expect, it, vi } from "vitest";

import type { AuditDetail } from "@/api/types";
import i18n from "@/i18n";
import { auditDetailText } from "@/i18n/auditDetail";
import { LOCALE_CODES } from "@/i18n/locales";
import { setAccountScope } from "@/lib/accountScope";

function detail(
  code: string,
  params: Record<string, string>,
  text = "",
  fields: AuditDetail["fields"] = [],
): AuditDetail {
  return { text, code, params, fields };
}

const regroup = detail(
  "set_account_group",
  { account: "desk-alpha", from: "<none>", to: "risk" },
  "Account desk-alpha group changed: <none> → risk",
);

describe("auditDetailText", () => {
  it("omits halt wording for an ordinary reset and labels a previous calculation halt", async () => {
    for (const language of LOCALE_CODES) {
      await i18n.changeLanguage(language);
      const plain = auditDetailText(
        detail("reset_account_pnl", {
          account: "desk",
          previousPnl: "12",
        }),
      );
      expect(plain).not.toContain("{{");
      expect(plain).not.toContain("halt");
      const halted = auditDetailText(
        detail("reset_account_pnl_previous_halt", {
          account: "desk",
          previousPnl: "12",
          previousHalt: "missing_fx",
        }),
      );
      expect(halted).not.toContain("missing_fx");
      expect(halted).not.toContain("{{");
      expect(halted.length).toBeGreaterThan(plain.length);
      if (language === "en")
        expect(halted).toMatch(/halt reason before reset:.*was missing\.$/);
    }
  });
  it.each(["reset_account_pnl", "reset_account_pnl_previous_halt"])(
    "drops the closing zeros of the previous P&L of %s in single-account mode",
    (code) => {
      const line = detail(code, {
        account: "main",
        previousPnl: "-12.5099",
        previousHalt: "missing_fx",
      });
      const two = { places: 2, hideZeros: false };
      expect(auditDetailText(line)).toMatch(/previous value -12\.5099(;|$)/);
      expect(auditDetailText(line, two)).toMatch(/previous value -12\.50(;|$)/);
      setAccountScope({
        accounts: false,
        account: "main",
        accountPnlReset: false,
      });
      expect(auditDetailText(line)).toMatch(/previous value -12\.5099(;|$)/);
      expect(auditDetailText(line, two)).toMatch(/previous value -12\.5(;|$)/);
    },
  );
  it("cuts and pads the decimals of a limit and leaves its other values", () => {
    const line = detail("set_limit", {}, "", [
      { name: "asset", value: "1.98765" },
      { name: "max_orders", value: "10" },
      ...[
        "max_quantity",
        "max_notional",
        "max_position",
        "max_short",
        "lower_bound",
        "upper_bound",
        "reservedAmountBefore",
        "reservationRemainder",
      ].map((name) => ({ name, value: "1.98765" })),
    ]);
    const values = auditDetailText(line, { places: 2, hideZeros: false })
      .match(/=\S+/g)
      ?.map((value) => value.slice(1));
    expect(values).toEqual(["1.98765", "10", ...Array(8).fill("1.98")]);
  });
  afterEach(async () => {
    vi.restoreAllMocks();
    await i18n.changeLanguage("en");
  });

  it("reads as the stored text in en when no value is a code", () => {
    expect(
      auditDetailText(
        detail(
          "create_account",
          { account: "desk-alpha" },
          "Account desk-alpha created",
        ),
      ),
    ).toBe("Account desk-alpha created");
  });

  it("fills the template of the current language and labels a sentinel", async () => {
    expect(auditDetailText(regroup)).toBe(
      "Account desk-alpha group changed: default group → risk",
    );

    await i18n.changeLanguage("ru");

    expect(auditDetailText(regroup)).toBe(
      "Изменение группы счёта desk-alpha: группа по умолчанию → risk",
    );
  });

  it("reads a limit change as a sentence in en", () => {
    const limit = detail(
      "set_limit",
      { policy: "rate_limit", scope: "account" },
      "Limit set: rate_limit (account) account=desk-alpha max_orders=5",
      [
        { name: "account", value: "desk-alpha" },
        { name: "max_orders", value: "5" },
      ],
    );

    expect(auditDetailText(limit)).toBe(
      "Limit set: Rate limit (Account) account=desk-alpha max orders=5",
    );
  });

  it("labels code values, field names and boolean values", async () => {
    await i18n.changeLanguage("es");

    const report = detail(
      "execution_report",
      {
        order: "ord-1",
        account: "desk-alpha",
        base: "BTC",
        quote: "USD",
        qty: "2",
        leavesQty: "0",
        status: "filled",
        blocks: "0",
      },
      "",
      [
        { name: "reservedAmountBefore", value: "120.50" },
        { name: "reservedAmountKind", value: "volume" },
        { name: "overfill", value: "true" },
        { name: "preReportReserveQty", value: "1" },
      ],
    );

    expect(auditDetailText(report)).toBe(
      "Informe de ejecución de la orden ord-1, cuenta desk-alpha, BTC/USD: " +
        "cant. 2, pendiente 0, Ejecutada, bloqueos: 0 " +
        "reserva enviada antes del informe (unidades de la orden)=120.50 " +
        "unidad de la orden=Volumen (cotización) " +
        "sobreejecución=sí reserva previa al informe=1",
    );

    await i18n.changeLanguage("ru");
    expect(auditDetailText(report)).toContain(
      "резерв, переданный до отчёта (в единицах ордера)=120.50 " +
        "единица ордера=Объём (котируемый) " +
        "переисполнение=да резерв до отчёта=1",
    );
  });

  it("preserves stored remainders and omits absent workflow fields", async () => {
    const workflow = detail("execution_report", {
      order: "ord-1",
      account: "desk",
      base: "AAPL",
      quote: "USD",
      qty: "",
      leavesQty: "2",
      status: "accepted",
      blocks: "0",
    });
    const expected = {
      en: "Execution report for order ord-1, account desk, AAPL/USD: qty , remaining 2, Accepted, blocks: 0",
      es: "Informe de ejecución de la orden ord-1, cuenta desk, AAPL/USD: cant. , pendiente 2, Aceptada, bloqueos: 0",
      "pt-BR":
        "Relatório de execução da ordem ord-1, conta desk, AAPL/USD: qtd. , restante 2, Aceita, bloqueios: 0",
      ru: "Отчёт об исполнении ордера ord-1, счёт desk, AAPL/USD: кол-во , осталось 2, Принят, блокировок: 0",
      "zh-CN":
        "订单 ord-1 的执行报告，账户 desk，AAPL/USD：数量 ，剩余 2，已接受，封锁数：0",
    };
    for (const [locale, text] of Object.entries(expected)) {
      await i18n.changeLanguage(locale);
      expect(auditDetailText(workflow)).toBe(text);
    }

    await i18n.changeLanguage("es");
    const text = expected.es;
    workflow.fields = [{ name: "reservationRemainder", value: "1" }];
    expect(auditDetailText(workflow)).toBe(text + " reserva restante=1");
    workflow.fields = [
      { name: "reservedAmountBefore", value: "2" },
      { name: "reservedAmountKind", value: "quantity" },
    ];
    expect(auditDetailText(workflow)).toBe(
      text +
        " reserva enviada antes del informe (unidades de la orden)=2 " +
        "unidad de la orden=Cantidad (base)",
    );
  });

  it("shows a detail without a code as its stored text", async () => {
    await i18n.changeLanguage("ru");

    expect(auditDetailText(detail("", {}, "manual note"))).toBe("manual note");
  });

  it("shows the stored text of a code with no template and warns once", async () => {
    await i18n.changeLanguage("es");
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const future = detail("future_detail", { account: "a" }, "future a");

    expect(auditDetailText(future)).toBe("future a");
    expect(auditDetailText(future)).toBe("future a");
    expect(warn).toHaveBeenCalledTimes(1);
    expect(warn).toHaveBeenCalledWith(
      'No catalog template for audit detail "future_detail" (audit:detail.future_detail); showing the stored text.',
    );
  });

  it("shows interpolation syntax inside a value as written", () => {
    const reason = "{{account}} $t(audit:title)";

    expect(
      auditDetailText(
        detail("block_account_reason", { account: "desk-alpha", reason }),
      ),
    ).toBe(`Account desk-alpha blocked: ${reason}`);
  });
});

const EN_TEMPLATES = i18n.getResource("en", "audit", "detail") as Record<
  string,
  string
>;
const EN_FIELDS = Object.keys(
  i18n.getResource("en", "audit", "detailField") as Record<string, string>,
);
const EN_VALUES = Object.keys(
  i18n.getResource("en", "audit", "detailValue") as Record<string, string>,
);

function placeholders(template: string): string[] {
  return [...template.matchAll(/\{\{(\w+)\}\}/g)].map((m) => m[1]).sort();
}

describe.each(LOCALE_CODES)("the %s audit detail catalog", (locale) => {
  it("fills every detail code with the en placeholders", () => {
    const mismatched = Object.entries(EN_TEMPLATES).filter(([code, en]) => {
      const template: unknown = i18n.getResource(
        locale,
        "audit",
        `detail.${code}`,
      );
      return (
        typeof template !== "string" ||
        template === "" ||
        placeholders(template).join() !== placeholders(en).join()
      );
    });

    expect(mismatched).toEqual([]);
  });

  it("labels every detail field and value", () => {
    const unlabelled = [
      ...EN_FIELDS.map((name) => `detailField.${name}`),
      ...EN_VALUES.map((name) => `detailValue.${name}`),
    ].filter((path) => {
      const label: unknown = i18n.getResource(locale, "audit", path);
      return typeof label !== "string" || label === "";
    });

    expect(unlabelled).toEqual([]);
  });
});
