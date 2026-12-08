'use strict';
(() => {
  const toggle = document.getElementById('nav-toggle');
  const nav = document.getElementById('app-nav');
  if (!toggle || !nav) return;
  function close() { toggle.setAttribute('aria-expanded', 'false'); nav.classList.remove('is-open'); }
  function select() {
    const section = location.pathname === '/operations' ? (location.hash.slice(1) || 'overview') : location.pathname.startsWith('/chats') ? 'chats' : 'sandboxes';
    document.querySelectorAll('[data-section]').forEach(a => {
      if (a.dataset.section === section) a.setAttribute('aria-current', 'page');
      else a.removeAttribute('aria-current');
    });
    close();
  }
  toggle.addEventListener('click', () => {
    const open = toggle.getAttribute('aria-expanded') !== 'true';
    toggle.setAttribute('aria-expanded', String(open)); nav.classList.toggle('is-open', open);
  });
  nav.addEventListener('click', e => { if (e.target.closest('a')) close(); });
  document.addEventListener('keydown', e => { if (e.key === 'Escape' && nav.classList.contains('is-open')) { close(); toggle.focus(); } });
  window.addEventListener('hashchange', select); select();
})();
