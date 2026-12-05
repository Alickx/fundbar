(() => {
  // The site ships in Chinese and English; runtime labels follow <html lang>.
  const en = (document.documentElement.lang || '').toLowerCase().startsWith('en');
  const reduce = matchMedia('(prefers-reduced-motion: reduce)').matches;

  // Reveal on scroll-in.
  if (!reduce && 'IntersectionObserver' in window) {
    const io = new IntersectionObserver((entries) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        entry.target.classList.add('is-visible');
        io.unobserve(entry.target);
      }
    }, { rootMargin: '0px 0px -10% 0px' });
    for (const el of document.querySelectorAll('[data-reveal]')) {
      const box = el.getBoundingClientRect();
      if (box.top < innerHeight && box.bottom > 0) continue;
      el.classList.add('is-pending');
      io.observe(el);
    }
  }

  const bar = document.querySelector('.progress');
  if (bar) {
    let queued = false;
    const draw = () => {
      queued = false;
      const max = document.documentElement.scrollHeight - innerHeight;
      bar.style.transform = 'scaleX(' + (max > 0 ? Math.min(1, Math.max(0, scrollY / max)) : 0) + ')';
    };
    addEventListener('scroll', () => {
      if (queued) return;
      queued = true;
      requestAnimationFrame(draw);
    }, { passive: true });
    addEventListener('resize', draw);
    draw();
  }

  const dialog = document.querySelector('#lightbox');
  if (dialog && typeof dialog.showModal === 'function') {
    const shot = dialog.querySelector('img');
    const caption = dialog.querySelector('#lightbox-caption');
    let lastFocus = null;
    const close = () => { if (dialog.open) dialog.close(); };

    document.addEventListener('click', (event) => {
      const trigger = event.target.closest('[data-zoom]');
      if (!trigger) return;
      const source = trigger.querySelector('img');
      if (!source) return;
      lastFocus = trigger;
      shot.src = source.currentSrc || source.src;
      shot.alt = source.alt;
      if (source.naturalWidth) {
        shot.width = source.naturalWidth;
        shot.height = source.naturalHeight;
      }
      const frame = trigger.closest('figure, .figure');
      const note = frame ? frame.querySelector('figcaption') : null;
      const parts = note ? Array.from(note.children).map((part) => part.textContent.trim()).filter(Boolean) : [];
      caption.textContent = parts.length ? parts.join(' · ') : (note ? note.textContent.trim() : '');
      dialog.showModal();
    });

    const closeButton = dialog.querySelector('.lightbox-close');
    if (closeButton) closeButton.addEventListener('click', close);
    dialog.addEventListener('click', (event) => {
      if (event.target === dialog) close();
    });
    dialog.addEventListener('close', () => {
      if (lastFocus) lastFocus.focus();
    });
  }

  const legacyCopy = (text) => {
    const area = document.createElement('textarea');
    area.value = text;
    area.className = 'sr-copy';
    area.setAttribute('readonly', '');
    document.body.appendChild(area);
    area.select();
    let ok = false;
    try {
      ok = document.execCommand('copy');
    } catch (err) {
      ok = false;
    }
    document.body.removeChild(area);
    return ok;
  };

  const copyText = (text) => {
    if (!(navigator.clipboard && navigator.clipboard.writeText)) {
      return Promise.resolve(legacyCopy(text));
    }
    return navigator.clipboard.writeText(text).then(() => true, () => legacyCopy(text));
  };

  document.addEventListener('click', (event) => {
    const button = event.target.closest('[data-copy]');
    if (!button) return;
    const status = button.parentElement.querySelector('[aria-live]');
    const label = button.textContent;
    copyText(button.getAttribute('data-copy')).then((ok) => {
      button.textContent = ok ? (en ? 'Copied' : '已复制') : (en ? 'Copy failed' : '复制失败');
      if (status) status.textContent = button.textContent;
      setTimeout(() => {
        button.textContent = label;
        if (status) status.textContent = '';
      }, 1600);
    });
  });

  for (const link of document.querySelectorAll('.nav-menu a')) {
    link.addEventListener('click', () => {
      const menu = link.closest('details');
      if (menu) menu.open = false;
    });
  }
})();
