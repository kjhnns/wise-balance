// Wise Balance - Scriptable Home Screen widget
// -------------------------------------------------
// Setup:
//   1. Install Scriptable from the App Store (free).
//   2. New script, paste this file.
//   3. Edit the two constants below (BASE_URL + TOKEN).
//   4. Long-press the Home Screen, add a Scriptable widget,
//      then long-press the widget -> Edit Widget -> Script: this one.
//
// The TOKEN is the lowercase-hex sha256 of your app password (NOT the
// password itself, and never the Wise API token). Generate it with:
//   printf '%s' 'your-app-password' | shasum -a 256
//
// ===== EDIT THESE TWO CONSTANTS =====
const BASE_URL = "https://wise.example.com"; // your deployment URL, no trailing slash
const TOKEN = "PUT_SHA256_HEX_OF_APP_PASSWORD_HERE";
// ====================================

// Which currency to show large at the top. If found in the balances it is
// used as the primary; otherwise the first balance is used.
const PRIMARY_CURRENCY = "EUR";

async function fetchBalances() {
  const req = new Request(`${BASE_URL.replace(/\/$/, "")}/api/balance`);
  req.headers = { Authorization: `Bearer ${TOKEN}` };
  req.timeoutInterval = 15;
  const res = await req.loadJSON();
  return res;
}

function formatAmount(n) {
  return Number(n).toLocaleString(undefined, {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  });
}

function pickPrimary(balances) {
  const idx = balances.findIndex((b) => b.currency === PRIMARY_CURRENCY);
  if (idx >= 0) {
    const primary = balances[idx];
    const rest = balances.filter((_, i) => i !== idx);
    return { primary, rest };
  }
  return { primary: balances[0], rest: balances.slice(1) };
}

function buildErrorWidget(message) {
  const w = new ListWidget();
  w.backgroundColor = new Color("#16223a");
  const title = w.addText("Wise Balance");
  title.font = Font.semiboldSystemFont(13);
  title.textColor = new Color("#93a4bf");
  w.addSpacer(6);
  const err = w.addText(message);
  err.font = Font.systemFont(12);
  err.textColor = new Color("#ff6b6b");
  return w;
}

function buildWidget(data) {
  const w = new ListWidget();
  w.backgroundColor = new Color("#16223a");

  const header = w.addText("Wise Balance");
  header.font = Font.semiboldSystemFont(12);
  header.textColor = new Color("#93a4bf");
  w.addSpacer(6);

  const balances = data.balances || [];
  if (balances.length === 0) {
    const none = w.addText("No balances");
    none.font = Font.systemFont(14);
    none.textColor = new Color("#e8eef7");
    return w;
  }

  const { primary, rest } = pickPrimary(balances);

  const primaryText = w.addText(`${primary.currency} ${formatAmount(primary.amount)}`);
  primaryText.font = Font.boldSystemFont(22);
  primaryText.textColor = new Color("#37c2a0");
  primaryText.minimumScaleFactor = 0.6;

  if (rest.length > 0) {
    w.addSpacer(4);
    for (const b of rest.slice(0, 4)) {
      const line = w.addText(`${b.currency} ${formatAmount(b.amount)}`);
      line.font = Font.systemFont(13);
      line.textColor = new Color("#e8eef7");
    }
  }

  w.addSpacer();

  let updated = "";
  if (data.fetched_at) {
    const d = new Date(data.fetched_at);
    if (!isNaN(d)) {
      const df = new DateFormatter();
      df.useNoDateStyle();
      df.useShortTimeStyle();
      updated = `Updated ${df.string(d)}`;
    }
  }
  const foot = w.addText(updated || "Updated just now");
  foot.font = Font.systemFont(10);
  foot.textColor = new Color("#93a4bf");

  return w;
}

let widget;
try {
  const data = await fetchBalances();
  widget = buildWidget(data);
} catch (e) {
  widget = buildErrorWidget("Could not load balance. Check URL/token.");
}

if (config.runsInWidget) {
  Script.setWidget(widget);
} else {
  widget.presentSmall();
}
Script.complete();
