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
