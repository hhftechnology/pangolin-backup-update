(() => {
  try {
    const saved = localStorage.getItem('pangolin-backup-move-theme')
    const dark = saved === 'dark' || (saved !== 'light' && matchMedia('(prefers-color-scheme: dark)').matches)
    document.documentElement.classList.toggle('dark', dark)
  } catch {
    // Ignore storage unavailability; React state initializes theme safely.
  }
})()
