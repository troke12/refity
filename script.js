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

  /* docs: a copy button on every code block */
  document.querySelectorAll('.docs-body pre:not(.mermaid)').forEach(function (pre) {
    var btn = document.createElement('button');
    btn.type = 'button'; btn.className = 'copy-mini'; btn.textContent = 'Copy';
    btn.setAttribute('aria-label', 'Copy code');
    btn.addEventListener('click', function () {
      var code = pre.querySelector('code') || pre;
      copyText(code.textContent.replace(/\s+$/, '')).then(function () { flash(btn, btn, true); }, function () { flash(btn, btn, false); });
    });
    pre.appendChild(btn);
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

  /* ---- docs: table of contents state ---- */
  var toc = document.querySelector('.docs-toc');
  var select = document.getElementById('docsJump');
  if (toc) {
    var links = Array.prototype.slice.call(toc.querySelectorAll('a[href*="#"]'));
    var sections = links.map(function (a) {
      var id = a.getAttribute('href').split('#')[1];
      return document.getElementById(id);
    });
    var setActive = function (idx) {
      links.forEach(function (a, i) {
        var on = i === idx;
        a.classList.toggle('active', on);
        if (on) a.setAttribute('aria-current', 'location'); else a.removeAttribute('aria-current');
      });
      if (select && idx >= 0 && sections[idx]) select.value = sections[idx].id;
    };
    var ticking = false;
    var update = function () {
      ticking = false;
      var idx = 0, line = Math.max(180, window.innerHeight * 0.3);
      for (var i = 0; i < sections.length; i++) {
        if (sections[i] && sections[i].getBoundingClientRect().top <= line) idx = i;
      }
      setActive(idx);
    };
    window.addEventListener('scroll', function () { if (!ticking) { ticking = true; requestAnimationFrame(update); } }, { passive: true });
    window.addEventListener('load', update);
    update();
  }
  if (select) {
    select.addEventListener('change', function () {
      var el = document.getElementById(select.value);
      if (el) { el.scrollIntoView({ behavior: reduce ? 'auto' : 'smooth' }); history.replaceState(null, '', 'docs.html#' + select.value); }
    });
  }
})();
