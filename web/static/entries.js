// htmx does not swap 4xx responses by default. The entry form answers 409 (value already exists) with the
// form re-rendered plus an error message, so allow that one status to be swapped into the page.
document.addEventListener('htmx:beforeSwap', function (e) {
  if (e.detail.xhr && e.detail.xhr.status === 409) {
    e.detail.shouldSwap = true;
    e.detail.isError = false;
  }
});

// Live hint for the match_type of a URL entry. Purely advisory: the server (suggestURLMatchType / NormalizeEntry)
// decides. Phone entries never get a hint.
function vsfMatchHint(form) {
  var hint = form.querySelector('#match-hint');
  var type = form.querySelector('[name=type]');
  var match = form.querySelector('select[name=match_type]');
  var value = form.querySelector('[name=value]');
  if (!hint || !type || !match || !value) return;

  var text = '';
  var v = value.value.trim();
  if (type.value === 'url' && v !== '') {
    var rest = v.replace(/^[a-z][a-z0-9+.\-]*:\/*/i, '').replace(/#.*$/, '');
    var hasQuery = rest.indexOf('?') >= 0;
    var path = rest.split('?')[0];
    var slash = path.indexOf('/');
    var hasPath = slash >= 0 && path.slice(slash).replace(/\/+/g, '') !== '';
    var m = match.value || 'domain';

    if (hasQuery && m !== 'exact') {
      text = 'Giá trị có query: chỉ "exact" nhận query (prefix không nhận, domain chỉ nhận host).';
    } else if (hasPath && m === 'domain') {
      text = 'Giá trị có path: nên chọn "prefix" (chặn path này và mọi path con, không chặn cả domain) hoặc "exact" (chỉ đúng URL).';
    } else if (!hasPath && !hasQuery && m !== 'domain') {
      text = 'Giá trị chỉ có host: "domain" chặn cả tên miền và subdomain; "' + m + '" chỉ chặn đúng host này.';
    }
  }

  hint.textContent = text;
}

document.addEventListener('input', function (e) {
  if (e.target.form && e.target.form.querySelector('#match-hint')) vsfMatchHint(e.target.form);
});
document.addEventListener('change', function (e) {
  if (e.target.form && e.target.form.querySelector('#match-hint')) vsfMatchHint(e.target.form);
});

// Entry form: a WHITELIST entry has no threat category, so lock Category (none) and Risk (0). Back to BLACKLIST the fields
// unlock with what was chosen before, or empty (both are required). The server applies the same rule in parseEntryForm.
function vsfLockWhitelist(form) {
  var white = form.elements.status.value === 'WHITELIST';
  [[form.elements.category, 'none'], [form.elements.risk_score, '0']].forEach(function (pair) {
    var field = pair[0];
    if (white === field.disabled) return;
    if (white) field.dataset.prev = field.value;
    field.value = white ? pair[1] : field.dataset.prev || '';
    field.disabled = white;
  });
}

// List filter: disable the categories that cannot occur with the chosen status, and reset one already selected.
function vsfLimitCategories(form) {
  var status = form.elements.status.value;
  var category = form.elements.category;
  var current = category.value;
  Array.prototype.forEach.call(category.options, function (o) {
    o.disabled = o.value !== '' &&
      ((status === 'WHITELIST' && o.value !== 'none') || (status === 'BLACKLIST' && o.value === 'none'));
    if (o.disabled && o.value === current) category.value = '';
  });
}

// Capture phase: runs before htmx reads the filter form on the same change event.
document.addEventListener('change', function (e) {
  if (e.target.name !== 'status' || !e.target.form) return;
  if (e.target.form.id === 'entry-form') vsfLockWhitelist(e.target.form);
  if (e.target.form.id === 'entry-filters') vsfLimitCategories(e.target.form);
}, true);

// Changing a filter while search results are shown repeats the search (POST) instead of silently dropping it.
document.addEventListener('htmx:configRequest', function (e) {
  if (e.target.id !== 'entry-filters' || !document.getElementById('search-active')) return;
  e.preventDefault();
  document.getElementById('entry-search').requestSubmit();
});

// "Có phải bạn muốn tìm": put the suggested domain in the search/check box and submit that form.
document.addEventListener('click', function (e) {
  var button = e.target.closest('[data-suggest]');
  var form = document.querySelector('form[data-lookup]');
  if (!button || !form) return;
  (form.elements.q || form.elements.value).value = button.dataset.suggest;
  form.requestSubmit();
});
