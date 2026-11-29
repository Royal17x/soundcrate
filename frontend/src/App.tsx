import { useCallback, useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import { Clipboard, Events } from '@wailsio/runtime'
import * as api from '../bindings/soundcrate/internal/app/service'
import type {
  Analysis,
  Diagnostics,
  GTAState,
  Job,
  LibraryItem,
  QueueSummary,
  Settings,
  Track,
} from '../bindings/soundcrate/internal/model/models'
import './style.css'

const tabs = [
  ['download', '↓', 'Скачать'],
  ['queue', '≡', 'Очередь'],
  ['library', '♫', 'Библиотека'],
  ['settings', '⚙', 'Настройки'],
] as const
type Tab = (typeof tabs)[number][0]
const stateLabel: Record<string, string> = {
  queued: 'В очереди',
  resolving: 'Подготовка',
  downloading: 'Скачивание',
  converting: 'Обработка',
  completed: 'Готово',
  failed: 'Ошибка',
  canceled: 'Отменено',
  interrupted: 'Прервано',
}
const active = ['resolving', 'downloading', 'converting']
const subtitle = (track: { artist: string }) => track.artist || 'Автор не указан'
const time = (ms: number) =>
  ms ? Math.floor(ms / 60000) + ':' + String(Math.floor(ms / 1000) % 60).padStart(2, '0') : '—'
const mb = (b: number) =>
  (b / 1048576).toLocaleString('ru-RU', { maximumFractionDigits: 1 }) + ' МБ'

function App() {
  const [tab, setTab] = useState<Tab>('download')
  const [url, setURL] = useState('')
  const [result, setResult] = useState<Analysis | null>(null)
  const [positions, setPositions] = useState<number[]>([])
  const [jobs, setJobs] = useState<Job[]>([])
  const [queue, setQueue] = useState<QueueSummary | null>(null)
  const [settings, setSettings] = useState<Settings | null>(null)
  const [library, setLibrary] = useState<LibraryItem[]>([])
  const [selection, setSelection] = useState<string[]>([])
  const [search, setSearch] = useState('')
  const [sort, setSort] = useState('recent')
  const [filter, setFilter] = useState('')
  const [version, setVersion] = useState(false)
  const [diagnostics, setDiagnostics] = useState<Diagnostics | null>(null)
  const [gta, setGTA] = useState<GTAState | null>(null)
  const [integrations, setIntegrations] = useState(false)
  const [notice, setNotice] = useState<{ text: string; error: boolean } | null>(null)
  const [busy, setBusy] = useState('')
  const tell = (text: string, error = false) => setNotice({ text, error })
  const refresh = useCallback(async () => {
    const [next, current] = await Promise.all([api.ListJobs(), api.GetQueue()])
    setJobs((previous) => {
      const byID = new Map(previous.map((job) => [job.id, job]))
      return (next ?? []).map((job) => {
        const live = byID.get(job.id)
        return live && active.includes(job.state) && live.bytesDone >= job.bytesDone
          ? {
              ...job,
              bytesDone: live.bytesDone,
              bytesTotal: live.bytesTotal,
              speedBps: live.speedBps,
              etaSeconds: live.etaSeconds,
            }
          : job
      })
    })
    setQueue(current)
  }, [])

  useEffect(() => {
    api
      .GetSettings()
      .then(setSettings)
      .catch((e) => setNotice({ text: String(e), error: true }))
    let running = false
    const tick = async () => {
      if (running) return
      running = true
      try {
        await refresh()
      } catch {
        /* The next tick can recover a transient bridge error. */
      } finally {
        running = false
      }
    }
    void tick()
    const off = Events.On('job:update', (event) => {
      const payload = Array.isArray(event.data) ? event.data[0] : event.data
      const job = payload as Job | undefined
      if (!job?.id) return
      setJobs((current) =>
        current.some((item) => item.id === job.id)
          ? current.map((item) => (item.id === job.id ? job : item))
          : [job, ...current],
      )
    })
    const interval = window.setInterval(tick, 900)
    return () => {
      window.clearInterval(interval)
      off()
    }
  }, [refresh])

  const searchLibrary = useCallback(async () => {
    const items = (await api.ListLibrary(search, sort)) ?? []
    setLibrary(items)
  }, [search, sort])
  useEffect(() => {
    if (tab !== 'library') return
    const timeout = window.setTimeout(() => {
      void searchLibrary().catch((e) => setNotice({ text: String(e), error: true }))
    }, 140)
    return () => window.clearTimeout(timeout)
  }, [tab, searchLibrary, queue?.completed])

  async function act(label: string, action: () => Promise<unknown>) {
    setBusy(label)
    setNotice(null)
    try {
      await action()
    } catch (e) {
      tell(e instanceof Error ? e.message : String(e), true)
    } finally {
      setBusy('')
    }
  }
  const changeTab = (next: Tab) => {
    setTab(next)
    setNotice(null)
  }
  const chooseFolder = () =>
    act('folder', async () => {
      const path = await api.ChooseDownloadFolder()
      if (path && settings) setSettings(await api.SaveSettings({ ...settings, downloadDir: path }))
    })
  const analyze = (event: FormEvent) => {
    event.preventDefault()
    setResult(null)
    setPositions([])
    setFilter('')
    void act('analyze', async () => {
      const next = await api.AnalyzeLink(url.trim())
      setResult(next)
      setPositions(
        next.playlist?.entries?.filter((entry) => entry.available).map((entry) => entry.position) ??
          [],
      )
    })
  }
  const entries = result?.playlist?.entries ?? []
  const available = entries.filter((entry) => entry.available)
  const chosen = new Set(positions)
  function submit(tracks: Track[]) {
    if (!result || !settings) return
    void act('enqueue', async () => {
      const added = await api.Enqueue({
        tracks,
        playlistId: result.playlist?.id ?? '',
        playlistTitle: result.playlist?.title ?? '',
        destDir: settings.downloadDir,
        duplicatePolicy: version ? 'version' : 'skip',
        sourceKind: result.kind,
      })
      await refresh()
      if (added.added > 0) setTab('queue')
      tell(added.message)
    })
  }
  const jobAction = (label: string, action: () => Promise<unknown>) =>
    act(label, async () => {
      await action()
      await refresh()
    })
  const importAudio = (folder: boolean) =>
    act('import', async () => {
      const path = folder ? await api.ChooseImportFolder() : ''
      const paths = folder ? (path ? [path] : []) : await api.ChooseImportFiles()
      if (paths?.length) {
        const added = await api.ImportFiles(paths)
        await searchLibrary()
        tell(added.message)
      }
    })
  async function setupGTA() {
    setGTA(await api.GTAState())
    setIntegrations(true)
  }
  const chooseGTA = () =>
    act('gta', async () => {
      const path = await api.ChooseGTATarget()
      if (path) {
        setGTA(await api.SetGTATarget(path))
        setSettings(await api.GetSettings())
      }
    })
  const shownSelection = selection.filter((id) => library.some((item) => item.id === id))
  const doExport = () =>
    act('export', async () => {
      const current = await api.GTAState()
      if (!current.selectedPath || !current.selectedId || !settings?.gtaTargetDir) {
        setGTA(current)
        setIntegrations(true)
        setTab('settings')
        tell('Выберите папку Self Radio, затем повторите экспорт из библиотеки.')
        return
      }
      const exported = await api.ExportToGTA({ libraryIds: shownSelection, createDir: true })
      await searchLibrary()
      tell(
        'Добавлено: ' +
          exported.exported +
          ' · Пропущено: ' +
          exported.skipped +
          ' · Конфликты: ' +
          exported.conflicts +
          ' · Ошибки: ' +
          exported.failed +
          (exported.messages?.length ? '. ' + exported.messages.join(' · ') : '') +
          (exported.exported
            ? '. В игре откройте настройки звука, запустите сканирование и выберите Self Radio.'
            : ''),
        exported.failed > 0,
      )
    })
  const toggle = <T,>(items: T[], item: T) =>
    items.includes(item) ? items.filter((value) => value !== item) : [...items, item]
  const locked = Boolean(busy)
  const page = tabs.find((item) => item[0] === tab)?.[2]

  return (
    <div className="shell">
      <aside className="sidebar">
        <div className="brand">
          <span className="mark" aria-hidden="true">
            <i />
            <i />
            <i />
            <i />
          </span>
          <span>SoundCrate</span>
        </div>
        <nav aria-label="Разделы">
          {tabs.map(([id, icon, label]) => (
            <button
              key={id}
              aria-current={tab === id ? 'page' : undefined}
              onClick={() => changeTab(id)}
            >
              <span className="navIcon" aria-hidden="true">
                {icon}
              </span>
              {label}
              {id === 'queue' && !!((queue?.active ?? 0) + (queue?.queued ?? 0)) && (
                <span className="count">{(queue?.active ?? 0) + (queue?.queued ?? 0)}</span>
              )}
            </button>
          ))}
        </nav>
      </aside>
      <main>
        <header className="top">
          <span>
            SoundCrate <span className="muted">/</span> {page}
          </span>
          <button
            disabled={!settings?.downloadDir || locked}
            className="quiet"
            onClick={() => void act('open', () => api.OpenFolder(settings!.downloadDir))}
          >
            Открыть папку ↗
          </button>
        </header>
        <div className="content">
          {notice && (
            <div
              className={'notice' + (notice.error ? ' error' : '')}
              role={notice.error ? 'alert' : 'status'}
            >
              <span>{notice.text}</span>
              <button aria-label="Закрыть сообщение" onClick={() => setNotice(null)}>
                ×
              </button>
            </div>
          )}
          {tab === 'download' && (
            <>
              <section className="intro">
                <div className="eyebrow">
                  <span className="dot" /> SOUNDCLOUD
                </div>
                <h1>
                  Скачайте музыку
                  <br />
                  по ссылке
                </h1>
                <p>Один трек или весь плейлист. Файлы сохраняются в выбранную папку.</p>
                <div className="signal" aria-hidden="true">
                  {[17, 29, 41, 64, 83, 62, 48, 72, 94, 64, 36, 57, 79, 53, 37, 22].map((v, i) => (
                    <i key={i} style={{ height: v + '%' }} />
                  ))}
                </div>
              </section>
              <section className="panel source">
                <form onSubmit={analyze}>
                  <label htmlFor="link">Ссылка на трек или плейлист</label>
                  <div className="formLine">
                    <input
                      id="link"
                      disabled={busy === 'analyze'}
                      placeholder="https://soundcloud.com/…"
                      spellCheck={false}
                      value={url}
                      onChange={(e) => {
                        setURL(e.target.value)
                        setResult(null)
                      }}
                    />
                    <button
                      type="button"
                      disabled={locked}
                      onClick={() =>
                        void act('clipboard', async () => {
                          setURL((await Clipboard.Text()).trim())
                          setResult(null)
                        })
                      }
                    >
                      Вставить
                    </button>
                    <button className="primary" disabled={!url.trim() || locked}>
                      {busy === 'analyze' ? 'Проверяем…' : 'Проверить ссылку'}
                    </button>
                  </div>
                </form>
                <div className="folder">
                  <span>Папка загрузок</span>
                  <strong title={settings?.downloadDir}>
                    {settings?.downloadDir || 'Загружаем настройки…'}
                  </strong>
                  <button
                    className="quiet"
                    disabled={!settings || locked}
                    onClick={() => void chooseFolder()}
                  >
                    Изменить
                  </button>
                </div>
              </section>
              {result && (
                <section className="panel results">
                  <div className="sectionHead">
                    <div>
                      <h2>{result.playlist?.title || result.track?.title || 'Аудиофайл'}</h2>
                      <p>
                        {result.playlist
                          ? result.playlist.author +
                            ' · В списке ' +
                            available.length +
                            ' из ' +
                            entries.length
                          : result.track
                            ? subtitle(result.track)
                            : result.sourceLabel}
                      </p>
                    </div>
                    {result.track && (
                      <button
                        className="primary"
                        disabled={locked || !settings}
                        onClick={() => submit([result.track!])}
                      >
                        Скачать трек
                      </button>
                    )}
                    {result.playlist && (
                      <button
                        className="primary"
                        disabled={!available.length || locked || !settings}
                        onClick={() => submit(available.map((entry) => entry.track))}
                      >
                        Скачать весь плейлист
                      </button>
                    )}
                  </div>
                  {(result.note || result.playlist?.note || result.directHint) && (
                    <p className="muted">
                      {result.note || result.playlist?.note || result.directHint}
                    </p>
                  )}
                  <label className="checkline">
                    <input
                      type="checkbox"
                      checked={version}
                      onChange={(e) => setVersion(e.target.checked)}
                    />{' '}
                    Сохранить ещё одну версию уже скачанных треков
                  </label>
                  {result.playlist && (
                    <>
                      <div className="toolbar">
                        <input
                          aria-label="Поиск в плейлисте"
                          placeholder="Поиск по трекам"
                          value={filter}
                          onChange={(e) => setFilter(e.target.value)}
                        />
                        <button
                          onClick={() =>
                            setPositions(
                              positions.length === available.length
                                ? []
                                : available.map((e) => e.position),
                            )
                          }
                        >
                          {positions.length === available.length
                            ? 'Снять выделение'
                            : 'Выбрать все доступные'}
                        </button>
                        <button
                          disabled={!positions.length || locked || !settings}
                          onClick={() =>
                            submit(
                              available
                                .filter((entry) => chosen.has(entry.position))
                                .map((entry) => entry.track),
                            )
                          }
                        >
                          Скачать выбранное ({positions.length})
                        </button>
                      </div>
                      <div className="trackList">
                        {entries
                          .filter((e) =>
                            (e.track.title + ' ' + e.track.artist)
                              .toLocaleLowerCase()
                              .includes(filter.toLocaleLowerCase()),
                          )
                          .map((e) => (
                            <div className="row" key={e.position}>
                              <input
                                type="checkbox"
                                aria-label={'Выбрать трек ' + e.position}
                                disabled={!e.available}
                                checked={chosen.has(e.position)}
                                onChange={() => setPositions((s) => toggle(s, e.position))}
                              />
                              <span className="index">{e.position}</span>
                              <div className="grow">
                                <strong>{e.track.title || 'Недоступный трек'}</strong>
                                <small>
                                  {e.available ? subtitle(e.track) : e.reason || 'Недоступен'}
                                </small>
                              </div>
                              <span className="muted">{time(e.track.durationMs)}</span>
                            </div>
                          ))}
                      </div>
                    </>
                  )}
                </section>
              )}
              {!result && (
                <p className="hint">Также можно вставить прямую HTTPS-ссылку на аудиофайл.</p>
              )}
            </>
          )}
          {tab === 'queue' && (
            <>
              <div className="pageTitle">
                <h1>Очередь</h1>
                <p>Текущие загрузки и результаты.</p>
              </div>
              <div className="metrics">
                {[
                  ['В очереди', queue?.queued],
                  ['Скачивается', queue?.active],
                  ['Готово', queue?.completed],
                  ['Ошибки', queue?.failed],
                ].map(([label, n]) => (
                  <div className="panel" key={label}>
                    <span>{label}</span>
                    <strong>{n ?? 0}</strong>
                  </div>
                ))}
              </div>
              <section className="panel">
                <div className="toolbar">
                  <button
                    disabled={locked}
                    onClick={() => void jobAction('pause', () => api.PauseQueue(!queue?.paused))}
                  >
                    {queue?.paused ? 'Продолжить очередь' : 'Приостановить новые'}
                  </button>
                  <button
                    disabled={locked || !((queue?.failed ?? 0) + (queue?.interrupted ?? 0))}
                    onClick={() => void jobAction('retry', api.RetryFailedJobs)}
                  >
                    Повторить ошибки
                  </button>
                  <button
                    disabled={
                      locked ||
                      !((queue?.failed ?? 0) + (queue?.completed ?? 0) + (queue?.canceled ?? 0))
                    }
                    onClick={() => void jobAction('clear', api.ClearFinishedJobs)}
                  >
                    Убрать завершённые
                  </button>
                </div>
                {!jobs.length && (
                  <div className="empty">Очередь пуста. Добавьте ссылку на вкладке «Скачать».</div>
                )}
                {jobs.map((job) => (
                  <div className="row queueRow" key={job.id}>
                    <div className="grow">
                      <strong>{job.title}</strong>
                      <small>
                        {subtitle(job)}
                        {job.playlistTitle ? ' · ' + job.playlistTitle : ''}
                      </small>
                      {job.error && (
                        <small className={job.state === 'failed' ? 'problem' : ''}>
                          {job.error}
                        </small>
                      )}
                      {active.includes(job.state) && (
                        <div className="progress">
                          <progress
                            aria-label={'Загрузка ' + job.title}
                            max={Math.max(1, job.bytesTotal)}
                            value={job.bytesTotal > 0 ? job.bytesDone : undefined}
                          />
                          <small>
                            {job.bytesDone > 0 ? mb(job.bytesDone) : ''}
                            {job.speedBps > 0 ? ' · ' + mb(job.speedBps) + '/с' : ''}
                            {job.etaSeconds > 0 ? ' · ' + time(job.etaSeconds * 1000) : ''}
                          </small>
                        </div>
                      )}
                    </div>
                    <span className={'pill ' + job.state}>
                      {stateLabel[job.state] || job.state}
                    </span>
                    {(job.state === 'queued' || active.includes(job.state)) && (
                      <button
                        disabled={locked}
                        onClick={() => void jobAction('cancel', () => api.CancelJob(job.id))}
                      >
                        Отменить
                      </button>
                    )}
                    {['failed', 'interrupted', 'canceled'].includes(job.state) && (
                      <button
                        disabled={locked}
                        onClick={() => void jobAction('retry', () => api.RetryJob(job.id))}
                      >
                        Повторить
                      </button>
                    )}
                    {job.state === 'completed' && job.resultId && (
                      <button
                        disabled={locked}
                        onClick={() => void act('open', () => api.OpenLibraryItem(job.resultId))}
                      >
                        Открыть
                      </button>
                    )}
                  </div>
                ))}
              </section>
            </>
          )}
          {tab === 'library' && (
            <>
              <div className="pageTitle">
                <h1>Библиотека</h1>
                <p>Скачанные треки и файлы с вашего компьютера.</p>
              </div>
              <section className="panel">
                <div className="toolbar">
                  <input
                    aria-label="Поиск в библиотеке"
                    placeholder="Поиск по названию и автору"
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                  />
                  <select
                    aria-label="Сортировка"
                    value={sort}
                    onChange={(e) => setSort(e.target.value)}
                  >
                    <option value="recent">Недавние</option>
                    <option value="title">По названию</option>
                    <option value="artist">По автору</option>
                    <option value="size">По размеру</option>
                  </select>
                  <button disabled={locked} onClick={() => void importAudio(false)}>
                    Импорт файлов
                  </button>
                  <button disabled={locked} onClick={() => void importAudio(true)}>
                    Импорт папки
                  </button>
                </div>
                <div className="toolbar secondary">
                  <button
                    disabled={!library.length}
                    onClick={() =>
                      setSelection(
                        shownSelection.length === library.length ? [] : library.map((i) => i.id),
                      )
                    }
                  >
                    {shownSelection.length === library.length && library.length
                      ? 'Снять выделение'
                      : 'Выбрать все'}
                  </button>
                  <button
                    disabled={locked || !shownSelection.length}
                    onClick={() => void doExport()}
                  >
                    Экспортировать в GTA Self Radio
                    {shownSelection.length ? ' (' + shownSelection.length + ')' : ''}
                  </button>
                </div>
                {!library.length && (
                  <div className="empty">
                    {search
                      ? 'Совпадений нет.'
                      : 'Здесь появится скачанная или импортированная музыка.'}
                  </div>
                )}
                {library.map((item) => (
                  <div className="row" key={item.id}>
                    <input
                      type="checkbox"
                      aria-label={'Выбрать ' + item.title}
                      checked={selection.includes(item.id)}
                      onChange={() => setSelection((s) => toggle(s, item.id))}
                    />
                    <div className="grow">
                      <strong>{item.title}</strong>
                      <small>
                        {subtitle(item)} ·{' '}
                        {item.provider === 'soundcloud'
                          ? 'SoundCloud'
                          : item.provider === 'local'
                            ? 'Импорт'
                            : 'Прямая ссылка'}
                        {item.gtaExported ? ' · Добавлен в Self Radio' : ''}
                      </small>
                    </div>
                    <span className="muted meta">
                      {item.format.toUpperCase()} · {time(item.durationMs)} · {mb(item.sizeBytes)}
                    </span>
                    <button
                      disabled={locked}
                      onClick={() => void act('play', () => api.OpenLibraryItem(item.id))}
                    >
                      Открыть
                    </button>
                    <button
                      disabled={locked}
                      onClick={() => void act('reveal', () => api.RevealFile(item.path))}
                    >
                      В папке
                    </button>
                    {item.sourceUrl && item.provider !== 'local' && (
                      <button
                        disabled={locked}
                        onClick={() => void act('source', () => api.OpenExternal(item.sourceUrl))}
                      >
                        Источник ↗
                      </button>
                    )}
                  </div>
                ))}
              </section>
            </>
          )}
          {tab === 'settings' && (
            <>
              <div className="pageTitle">
                <h1>Настройки</h1>
                <p>Папка, очередь и дополнительные интеграции.</p>
              </div>
              {settings && (
                <section className="panel settingPanel">
                  <h2>Загрузки</h2>
                  <div className="folder">
                    <span>Папка загрузок</span>
                    <strong>{settings.downloadDir}</strong>
                    <button disabled={locked} onClick={() => void chooseFolder()}>
                      Изменить
                    </button>
                  </div>
                  <label className="field">
                    Одновременные загрузки
                    <select
                      value={settings.parallelism}
                      disabled={locked}
                      onChange={(e) => {
                        const parallelism = Number(e.target.value)
                        void act('save', async () =>
                          setSettings(await api.SaveSettings({ ...settings, parallelism })),
                        )
                      }}
                    >
                      {[1, 2, 3, 4].map((n) => (
                        <option key={n}>{n}</option>
                      ))}
                    </select>
                  </label>
                </section>
              )}
              <section className="panel settingPanel">
                <div className="sectionHead">
                  <div>
                    <h2>Инструменты</h2>
                    <p>Проверка версии и пути к загрузчику и конвертеру.</p>
                  </div>
                  <button
                    disabled={locked}
                    onClick={() =>
                      void act('diagnostics', async () =>
                        setDiagnostics(await api.RunDiagnostics()),
                      )
                    }
                  >
                    {busy === 'diagnostics' ? 'Проверяем…' : 'Проверить'}
                  </button>
                </div>
                {diagnostics?.tools?.map((tool) => (
                  <div className="row" key={tool.name}>
                    <div className="grow">
                      <strong>{tool.label}</strong>
                      <small>{tool.ok ? tool.version + ' · ' + tool.path : tool.error}</small>
                    </div>
                    <span className={'pill ' + (tool.ok ? 'completed' : 'failed')}>
                      {tool.ok ? 'Готов' : 'Недоступен'}
                    </span>
                  </div>
                ))}
                {diagnostics && settings && (
                  <form
                    className="toolPaths"
                    onSubmit={(e) => {
                      e.preventDefault()
                      void act('save', async () => {
                        setSettings(await api.SaveSettings(settings))
                        setDiagnostics(await api.RunDiagnostics())
                      })
                    }}
                  >
                    {(
                      [
                        ['yt-dlp', 'ytdlpPath'],
                        ['FFmpeg', 'ffmpegPath'],
                        ['ffprobe', 'ffprobePath'],
                      ] as const
                    ).map(([label, key]) => (
                      <label className="field" key={key}>
                        {label}
                        <input
                          value={settings[key]}
                          onChange={(e) => setSettings({ ...settings, [key]: e.target.value })}
                          placeholder="Из комплекта или PATH"
                        />
                      </label>
                    ))}
                    <button disabled={locked}>Сохранить пути</button>
                  </form>
                )}
              </section>
              <section className="panel settingPanel">
                <div className="sectionHead">
                  <div>
                    <h2>GTA Self Radio</h2>
                    <p>Копирует аудио в папку User Music для локального радио на PC.</p>
                  </div>
                  <button disabled={locked} onClick={() => void act('integration', setupGTA)}>
                    Настроить
                  </button>
                </div>
                {integrations && gta && (
                  <>
                    <div className="toolbar">
                      <select
                        aria-label="Версия GTA"
                        value={gta.selectedId || ''}
                        onChange={(e) => {
                          const id = e.target.value
                          if (id && id !== 'custom')
                            void act('profile', async () => {
                              setGTA(await api.SelectGTAProfile(id))
                              setSettings(await api.GetSettings())
                            })
                        }}
                      >
                        <option value="">Выберите версию игры</option>
                        {gta.profiles?.map((p) => (
                          <option key={p.id} value={p.id}>
                            {p.label}
                          </option>
                        ))}
                        {gta.selectedId === 'custom' && <option value="custom">Своя папка</option>}
                      </select>
                      <button disabled={locked} onClick={() => void chooseGTA()}>
                        Выбрать папку
                      </button>
                      <button
                        disabled={!gta.targetReady || locked}
                        onClick={() => void act('open', () => api.OpenFolder(gta.selectedPath))}
                      >
                        Открыть папку
                      </button>
                    </div>
                    <p className="muted">
                      {gta.selectedPath || gta.note || 'Папка ещё не выбрана.'}
                    </p>
                    <p className="hint">
                      После экспорта откройте в GTA настройки звука, запустите сканирование музыки и
                      выберите Self Radio.
                    </p>
                  </>
                )}
              </section>
            </>
          )}
        </div>
      </main>
    </div>
  )
}

export default App
