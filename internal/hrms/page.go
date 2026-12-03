package hrms

// JavaScript run inside the HRMS timesheet page. findPickersJS and tagRowsJS are
// copied from timesheet-sync's scripts/hrms.mjs (ensureMonth/findPickers and tagRows),
// so both tools read the page the same way. If HRMS's layout changes, fix them here.

const monthPickerReadyJS = `(() => [...document.querySelectorAll('select')]
  .some(s => [...s.options].some(o => o.text.trim() === 'January')))()`

const loginFormJS = `!!document.querySelector('input[placeholder*="email" i]')`

const timesheetLinkJS = `(() => { const a = document.querySelector('a[href^="/timesheet/"]'); return a ? a.getAttribute('href') : ''; })()`

// The page has a month <select> (January..December) and a year <select> (2021..2030).
const findPickersJS = `(() => {
  const sels = [...document.querySelectorAll('select')];
  const texts = (s) => [...s.options].map((o) => o.text.trim());
  const mi = sels.findIndex((s) => texts(s).includes('January') && texts(s).includes('December'));
  const yi = sels.findIndex((s) => s.options.length > 0 && texts(s).every((t) => /^\d{4}$/.test(t)));
  return { mi, yi, month: mi >= 0 ? (sels[mi].options[sels[mi].selectedIndex]?.text.trim() ?? '') : '',
    year: yi >= 0 ? (sels[yi].options[sels[yi].selectedIndex]?.text.trim() ?? '') : '' };
})()`

// selectOptionJS(index, label) picks an option by its text and fires input + change,
// as Playwright's selectOption does.
const selectOptionJS = `((idx, label) => {
  const s = document.querySelectorAll('select')[idx];
  if (!s) return false;
  const o = [...s.options].find((o) => o.text.trim() === label);
  if (!o) return false;
  s.value = o.value;
  o.selected = true;
  s.dispatchEvent(new Event('input', { bubbles: true }));
  s.dispatchEvent(new Event('change', { bubbles: true }));
  return true;
})`

const textPresentJS = `((t) => document.body && document.body.innerText.includes(t))`

// Tag every "Activities" textarea with the date (dd/mm/yyyy) of the row it belongs to.
const tagRowsJS = `(() => {
  const re = /\b\d{2}\/\d{2}\/\d{4}\b/g;
  return [...document.querySelectorAll('textarea')].map((ta, index) => {
    ta.removeAttribute('data-ts-date');
    let el = ta.parentElement;
    let date = null;
    while (el && el !== document.body) {
      const found = new Set((el.innerText || '').match(re) || []);
      if (found.size === 1) { date = [...found][0]; break; }
      if (found.size > 1) break;
      el = el.parentElement;
    }
    if (date) ta.setAttribute('data-ts-date', date);
    return { index, date: date || '', value: ta.value, locked: ta.disabled || ta.readOnly, placeholder: ta.placeholder || '' };
  });
})()`

// focusRowJS(dmy) scrolls to the row's textarea, focuses it and selects its text, so the
// next Input.insertText replaces it (what Playwright's fill does).
const focusRowJS = `((dmy) => {
  const ta = document.querySelector('textarea[data-ts-date="' + dmy + '"]');
  if (!ta) return false;
  ta.scrollIntoView({ block: 'center' });
  ta.focus();
  ta.select();
  return true;
})`

const commitRowJS = `((dmy) => {
  const ta = document.querySelector('textarea[data-ts-date="' + dmy + '"]');
  if (!ta) return false;
  ta.dispatchEvent(new Event('change', { bubbles: true }));
  ta.blur();
  return true;
})`

// submitLoginJS(email) fills HRMS's own login form (email only) and clicks Login.
const submitLoginJS = `((email) => {
  const f = document.querySelector('form[action="/ilogin"]');
  if (!f) return 'no login form';
  const i = f.querySelector('input[type="email"]');
  if (!i) return 'no email box';
  i.focus();
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(i, email);
  i.dispatchEvent(new Event('input', { bubbles: true }));
  i.dispatchEvent(new Event('change', { bubbles: true }));
  const b = [...f.querySelectorAll('button, input[type="submit"]')]
    .find((b) => /^login$/i.test((b.innerText || b.value || '').trim()));
  if (!b) return 'no Login button';
  b.click();
  return 'ok';
})`

const inspectJS = `(() => {
  const ta = [...document.querySelectorAll('textarea')];
  const climb = (el, n) => { for (let i = 0; i < n && el.parentElement; i++) el = el.parentElement; return el; };
  return {
    url: location.href,
    heading: ([...document.querySelectorAll('body *')].find((e) => /TIMESHEET FOR/i.test(e.textContent) && e.children.length === 0) || {}).textContent || '',
    selects: [...document.querySelectorAll('select')].map((s) => ({ name: s.name, value: s.value, options: [...s.options].map((o) => o.text).slice(0, 15) })),
    textareaCount: ta.length,
    sampleRows: ta.slice(0, 3).map((t) => climb(t, 6).outerHTML.slice(0, 6000)),
  };
})()`
