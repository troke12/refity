(function () {
  'use strict';
  var reduce = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

  /* ---- mobile nav ---- */
  var toggle = document.getElementById('navToggle');
  var mobile = document.getElementById('navMobile');
  if (toggle && mobile) {
    var setOpen = function (open) {
      mobile.classList.toggle('open', open);
      toggle.setAttribute('aria-expanded', open ? 'true' : 'false');
      toggle.setAttribute('aria-label', open ? 'Close menu' : 'Open menu');
    };
    toggle.addEventListener('click', function () { setOpen(!mobile.classList.contains('open')); });
    mobile.querySelectorAll('a').forEach(function (a) { a.addEventListener('click', function () { setOpen(false); }); });
    document.addEventListener('keydown', function (e) { if (e.key === 'Escape') setOpen(false); });
  }

  /* ---- clipboard ---- */
  function copyText(text) {
    if (navigator.clipboard && window.isSecureContext) return navigator.clipboard.writeText(text);
    return new Promise(function (resolve, reject) {
      var ta = document.createElement('textarea');
      ta.value = text; ta.setAttribute('readonly', ''); ta.style.position = 'fixed'; ta.style.opacity = '0';
      document.body.appendChild(ta); ta.select();
      try { document.execCommand('copy') ? resolve() : reject(new Error('copy failed')); } catch (err) { reject(err); }
      document.body.removeChild(ta);
    });
  }
  function flash(btn, labelEl, ok) {
    var original = labelEl.textContent;
    btn.setAttribute('data-state', ok ? 'done' : 'error');
    labelEl.textContent = ok ? 'Copied' : 'Select it';
    setTimeout(function () { btn.removeAttribute('data-state'); labelEl.textContent = original; }, 1800);
  }

  document.querySelectorAll('[data-copy]').forEach(function (btn) {
    var target = document.getElementById(btn.getAttribute('data-copy'));
    var label = btn.querySelector('.label') || btn;
    if (!target) return;
    btn.addEventListener('click', function () {
      var text = target.getAttribute('data-text') || target.textContent;
      copyText(text.trim()).then(function () { flash(btn, label, true); }, function () { flash(btn, label, false); });
    });
  });

  /* ---- hero: a push lands on the shelf ---- */
  var vault = document.getElementById('vault');
  if (vault) {
    var carts = vault.querySelectorAll('.cart');
    var out = document.getElementById('vaultOut');
    var replay = document.getElementById('vaultReplay');
    var paths = Array.prototype.map.call(carts, function (c) { return c.getAttribute('data-path'); });
    var timers = [];
    carts.forEach(function (c, i) { c.style.setProperty('--i', i); });

    function clearTimers() { timers.forEach(clearTimeout); timers = []; }
    function settle() { if (out) out.textContent = paths[paths.length - 1]; }

    function push() {
      clearTimers();
      if (reduce) { settle(); return; }
      vault.classList.remove('is-pushing');
      vault.classList.add('is-staged');
      void vault.offsetWidth;
      vault.classList.add('is-pushing');
      vault.classList.remove('is-staged');
      paths.forEach(function (p, i) {
        timers.push(setTimeout(function () { if (out) out.textContent = p; }, 140 * i + 250));
      });
      timers.push(setTimeout(function () { vault.classList.remove('is-pushing'); }, 140 * paths.length + 1400));
    }

    if (replay) replay.addEventListener('click', push);
    if ('IntersectionObserver' in window && !reduce) {
      var io = new IntersectionObserver(function (entries) {
        if (entries[0].isIntersecting) { push(); io.disconnect(); }
      }, { threshold: 0.35 });
      io.observe(vault);
    } else { settle(); }
  }

  /* ---- docs: code copy ---- */
  document.querySelectorAll('.codeblock').forEach(function (block) {
    var btn = block.querySelector('.codeblock-copy');
    var code = block.querySelector('pre code');
    if (!btn || !code) return;
    var label = btn.querySelector('.label') || btn;
    btn.addEventListener('click', function () {
      copyText(code.textContent.replace(/\s+$/, '')).then(function () { flash(btn, label, true); }, function () { flash(btn, label, false); });
    });
  });

  /* ---- docs: sidebar drawer on small screens ---- */
  var side = document.getElementById('docsSide');
  var menuBtn = document.getElementById('docsMenu');
  if (side && menuBtn) {
    var setSide = function (open) {
      side.classList.toggle('open', open);
      menuBtn.setAttribute('aria-expanded', open ? 'true' : 'false');
      document.body.classList.toggle('side-open', open);
    };
    menuBtn.addEventListener('click', function () { setSide(!side.classList.contains('open')); });
    document.addEventListener('keydown', function (e) { if (e.key === 'Escape') setSide(false); });
    document.addEventListener('click', function (e) {
      if (side.classList.contains('open') && !side.contains(e.target) && !menuBtn.contains(e.target)) setSide(false);
    });
    var cur = side.querySelector('.docs-nav a.active');
    if (cur && window.matchMedia('(min-width: 861px)').matches) {
      var r = cur.getBoundingClientRect();
      if (r.bottom > side.clientHeight) side.scrollTop = r.top - side.clientHeight / 2;
    }
  }

  /* ---- docs: on this page ---- */
  var otp = Array.prototype.slice.call(document.querySelectorAll('.otp-list a'));
  if (otp.length) {
    var heads = otp.map(function (a) { return document.getElementById(a.getAttribute('href').split('#')[1]); });
    var ticking = false;
    var spy = function () {
      ticking = false;
      var line = 120, idx = -1;
      for (var i = 0; i < heads.length; i++) { if (heads[i] && heads[i].getBoundingClientRect().top <= line) idx = i; }
      if ((window.innerHeight + window.scrollY) >= document.documentElement.scrollHeight - 4) idx = heads.length - 1;
      otp.forEach(function (a, i) { a.classList.toggle('active', i === idx); });
    };
    window.addEventListener('scroll', function () { if (!ticking) { ticking = true; requestAnimationFrame(spy); } }, { passive: true });
    window.addEventListener('load', spy);
    spy();
  }

  /* ---- docs: search ---- */
  var input = document.getElementById('docsSearch');
  var results = document.getElementById('docsResults');
  if (input && results) {
    var index = null, loading = null, sel = -1;
    var load = function () {
      if (index || loading) return loading;
      loading = fetch('docs/search-index.json').then(function (r) { return r.json(); }).then(function (j) { index = j; return j; });
      return loading;
    };
    var esc = function (t) { return t.replace(/[&<>"]/g, function (c) { return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]; }); };
    var mark = function (t, q) {
      var i = t.toLowerCase().indexOf(q);
      return i < 0 ? esc(t) : esc(t.slice(0, i)) + '<mark>' + esc(t.slice(i, i + q.length)) + '</mark>' + esc(t.slice(i + q.length));
    };
    var render = function () {
      var q = input.value.trim().toLowerCase();
      sel = -1;
      if (q.length < 2) { results.hidden = true; results.innerHTML = ''; return; }
      load().then(function () {
        var hits = [];
        index.forEach(function (p) {
          if (p.t.toLowerCase().indexOf(q) >= 0) hits.push({ s: 3, u: p.u, t: p.t, sub: p.g });
          p.h.forEach(function (h) { if (h[1].toLowerCase().indexOf(q) >= 0) hits.push({ s: 2, u: p.u + '#' + h[0], t: h[1], sub: p.t }); });
          var x = p.x.toLowerCase().indexOf(q);
          if (x >= 0) {
            var a = Math.max(0, x - 40);
            hits.push({ s: 1, u: p.u, t: p.t, sub: (a > 0 ? '…' : '') + p.x.slice(a, x + q.length + 60) + '…' });
          }
        });
        hits.sort(function (a, b) { return b.s - a.s; });
        var seen = {}, out = [];
        hits.forEach(function (h) { var k = h.u + '|' + h.t; if (!seen[k] && out.length < 8) { seen[k] = 1; out.push(h); } });
        if (!out.length) { results.innerHTML = '<li class="empty">No results for “' + esc(input.value.trim()) + '”</li>'; results.hidden = false; return; }
        results.innerHTML = out.map(function (h, i) {
          return '<li><a role="option" id="sr' + i + '" href="' + h.u + '">' + mark(h.t, q) + '<small>' + mark(h.sub, q) + '</small></a></li>';
        }).join('');
        results.hidden = false;
      });
    };
    var move = function (d) {
      var items = results.querySelectorAll('a'); if (!items.length) return;
      sel = (sel + d + items.length) % items.length;
      items.forEach(function (a, i) { a.setAttribute('aria-selected', i === sel ? 'true' : 'false'); });
      input.setAttribute('aria-activedescendant', 'sr' + sel);
      items[sel].scrollIntoView({ block: 'nearest' });
    };
    input.addEventListener('input', render);
    input.addEventListener('focus', load);
    input.addEventListener('keydown', function (e) {
      if (e.key === 'ArrowDown') { e.preventDefault(); move(1); }
      else if (e.key === 'ArrowUp') { e.preventDefault(); move(-1); }
      else if (e.key === 'Enter') {
        var items = results.querySelectorAll('a');
        var t = items[sel >= 0 ? sel : 0]; if (t) { e.preventDefault(); t.click(); }
      } else if (e.key === 'Escape') { input.value = ''; render(); input.blur(); }
    });
    document.addEventListener('keydown', function (e) {
      if (e.key === '/' && document.activeElement !== input && !/input|textarea|select/i.test(document.activeElement.tagName)) {
        e.preventDefault();
        if (side && menuBtn && window.matchMedia('(max-width: 860px)').matches) menuBtn.click();
        input.focus();
      }
    });
  }
})();
