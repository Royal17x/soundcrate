# Как запустить разработку SoundCrate в OpenCode

Проверено по документации 29 ноября 2026 года. В наборе находится подробное задание для разработки, а не готовый загрузчик. Ничего не нужно вставлять в системный промпт DeepSeek: OpenCode должен работать с файлами проекта и инструментами.

## 1. Подготовь папку

Распакуй архив в отдельную папку, например `C:\dev\soundcrate`. Открывай в OpenCode именно папку, содержащую `PROMPT.md` и `AGENTS.md`, а не родительскую папку архива.

Что уже подготовлено:
- `PROMPT.md` — полное задание, критерии приёмки и порядок реализации.
- `AGENTS.md` — постоянные инструкции проекта. OpenCode поддерживает этот файл; его нужно хранить в Git. [Документация](https://opencode.ai/docs/instructions/).
- `START.txt` — короткая команда для первого сообщения агенту.
- `config-examples/` — два отдельных примера разрешений для OpenCode V1 и V2.
- `.gitignore` — исключения для секретов, аудио, временных данных и сборок.

Команда `/init` для этого набора не обязательна: правила AGENTS.md уже написаны. Не заменяй их автоматически сгенерированным кратким описанием до начала работы.

## 2. Проверь инструменты

В PowerShell:

```powershell
git --version
go version
node --version
npm --version
opencode --version
gh --version
```

Git, Go и Node.js уже обнаружены в среде, в которой подготовлен этот набор. Команды `opencode` и `gh` в PATH этой среды не обнаружены; если у тебя они установлены отдельно, достаточно открыть новый терминал или указать правильный путь.

Для GitHub CLI можно использовать официальный установщик с https://cli.github.com/ или пакет Windows:

```powershell
winget install --id GitHub.cli --exact
```

Для новой установки OpenCode используй актуальную официальную страницу https://opencode.ai/download. На дату подготовки она предлагает CLI V2 через npm:

```powershell
npm install -g @opencode/cli
```

Если уже пользуешься OpenCode V1, менять рабочую установку только ради этого проекта не требуется. Форматы конфигурации версий различаются. В официальной инструкции DeepSeek рекомендуется OpenCode не ниже v1.18.30. [Инструкция DeepSeek](https://api-docs.deepseek.com/quick_start/agent_integrations/opencode/).

Wails, FFmpeg, yt-dlp, сборочные инструменты и упаковку должен настроить агент по PROMPT.md после проверки совместимых версий. Не ставь наугад одновременно Wails v2 и v3. Нужные для разработки Go/Node не станут требованиями для пользователя готовой сборки.

## 3. Инициализация Git и создание GitHub-репозитория

Этот раздел — простой способ через вход GitHub CLI. Он использует доступ твоего GitHub-аккаунта и не ограничивает авторизацию одним репозиторием. Если нужен именно доступ только к одному репозиторию, используй следующий раздел вместо `gh auth login`.

Войди сам через браузер:

```powershell
gh auth login --hostname github.com --git-protocol https --web
gh auth setup-git
gh auth status
```

Официальная справка: [вход GitHub CLI](https://cli.github.com/manual/gh_auth_login).

Перейди в распакованную папку проекта, например:

```powershell
Set-Location C:\dev\soundcrate
git init -b main
git config --get user.name
git config --get user.email
```

Если имя/email отсутствуют, укажи свои значения локально для этого проекта. Email можно взять из GitHub → Settings → Emails, включая выданный GitHub адрес noreply:

```powershell
git config user.name "Твоё имя"
git config user.email "Твой email из настроек GitHub"
```

После этого сохрани стартовый набор и создай закрытый репозиторий:

```powershell
git add AGENTS.md PROMPT.md START.txt SETUP-RU.md README.md .gitignore config-examples
git commit -m "chore: add SoundCrate implementation brief"
gh repo create soundcrate --private --source=. --remote=origin --push
```

Команда создаёт репозиторий в твоём аккаунте и отправляет первый настоящий коммит. Если имя занято, выбери другое. Не используй `--public`, если пока хочешь закрытый проект. [Справка создания репозитория](https://cli.github.com/manual/gh_repo_create).

Дополнительный GitHub MCP-сервер для такой работы не нужен: локальные файлы и Git дают агенту всё необходимое для разработки и push. Для Issues/PR позже можно использовать gh или отдельную интеграцию.

Если репозиторий уже существует и пустой, вместо `gh repo create`:

```powershell
git remote add origin https://github.com/YOUR_LOGIN/soundcrate.git
git push -u origin main
```

Здесь `YOUR_LOGIN` замени своим логином. Если в удалённом репозитории уже есть коммиты, сначала клонируй его и перенеси в клон файлы набора; не перетирай историю.

## 4. Если агенту нужен доступ только к одному репозиторию

1. На GitHub самостоятельно создай новый **Private** репозиторий `soundcrate`. Если используешь этот набор, не добавляй на сайте README, .gitignore и license: первый коммит будет локальным.
2. Открой GitHub → Settings → Developer settings → Personal access tokens → Fine-grained tokens → Generate new token.
3. Выбери владельца и **Only select repositories → soundcrate**; задай срок действия, например 30 дней.
4. Разрешения репозитория: **Contents: Read and write**. Для отправки файлов `.github/workflows/` добавь **Workflows: Read and write**. **Pull requests: Read and write** понадобится только для создания PR. Остальные разрешения без необходимости не добавляй.
5. Не вставляй токен в промпт, README, URL remote или файл проекта. Для HTTPS Git используй Git Credential Manager с PAT; для gh — переменную `GH_TOKEN`, вводимую вручную вне разговора с моделью. Для работы gh с fine-grained PAT официальная справка предпочитает `GH_TOKEN` варианту `--with-token`.

Например, в PowerShell 7 можно ввести токен скрыто, не сохраняя его текст в истории команд:

```powershell
$env:GH_TOKEN = Read-Host 'Fine-grained GitHub token' -MaskInput
gh auth setup-git
```

Запускай `opencode` из этого же терминала, чтобы его GitHub CLI унаследовал переменную. Не выводи её значение. После завершения работы в терминале:

```powershell
Remove-Item Env:GH_TOKEN
```

При использовании общего фонового сервера OpenCode переменные уже запущенного сервера могут отличаться от переменных нового терминала. Для V2 с таким способом авторизации запускай `opencode --standalone`, чтобы процесс получил текущую среду. Не пытайся исправлять это сохранением PAT в репозитории.

Инициализируй локальный Git и сделай первый коммит, как в предыдущем разделе, затем добавь URL уже созданного репозитория и выполни push. Не запускай `gh repo create` с токеном, ограниченным уже существующим репозиторием.

Документация: [fine-grained PAT](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/managing-your-personal-access-tokens), [разрешения токенов](https://docs.github.com/en/rest/authentication/permissions-required-for-fine-grained-personal-access-tokens), [GitHub CLI authentication](https://cli.github.com/manual/gh_auth_login), [OpenCode standalone](https://opencode.ai/docs/cli/).

## 5. Подключи DeepSeek

В папке проекта запусти:

```powershell
opencode
```

Внутри OpenCode:

```text
/connect
```

Выбери DeepSeek и введи API key в предусмотренный OpenCode экран авторизации. Затем:

```text
/models
```

Выбери Flash нужного провайдера. По текущей официальной документации API ID — `deepseek-flash`, версия — DeepSeek-V4.1-Flash-1017. Устаревший ID `deepseek-v4-flash` пока обслуживается как алиас. В OpenCode полный ID включает префикс провайдера, поэтому выбирай фактическую запись из `/models`, не угадывай её.

В шаблонах конфигурации поле `model` намеренно не заполнено: выбор через `/models` не ломает уже настроенного провайдера. Если хочешь постоянный default, добавь `"model": "ТОЧНЫЙ_PROVIDER_ID/ТОЧНЫЙ_MODEL_ID"` с реальным значением из установленной версии OpenCode. Если работаешь через сторонний шлюз, ID и стоимость определяет этот шлюз.

Источники: [модель и API ID DeepSeek](https://api-docs.deepseek.com/quick_start/pricing/), [провайдеры OpenCode](https://opencode.ai/docs/providers/), [выбор моделей](https://opencode.ai/docs/models/).

Бесплатность функций SoundCrate означает отсутствие платной подписки в нашем приложении. Разработка через платный API модели оплачивается отдельно по тарифам провайдера.

## 6. Настрой разрешения нужной версии

До запуска рабочей сессии проверь `opencode --version`. Скопируй ровно один пример в корень проекта под именем `opencode.jsonc`.

Для V2:

```powershell
Copy-Item config-examples/opencode-v2.json opencode.jsonc
```

Для V1:

```powershell
Copy-Item config-examples/opencode-v1.json opencode.jsonc
```

Если свой `opencode.json`/`opencode.jsonc` уже существует, объедини настройки вместо замены. V1 использует `permission` и `bash`, V2 — `permissions` и `shell`; смешивать их нельзя. [V1](https://opencode.ai/v1/docs/permissions/), [V2](https://opencode.ai/docs/permissions/).

Примеры разрешают обычное редактирование, чтение документации, сборку и выбранные Git-команды, включая обычный push. Неизвестные shell-команды и выход за проект требуют решения в интерфейсе OpenCode. Это конфигурация инструментов, а не изоляция ОС; произвольные программы из разрешённых команд работают с правами пользователя. Разрешения GitHub дополнительно определяются выбранным способом авторизации.

Конфигурацию можно закоммитить после выбора версии:

```powershell
git add opencode.jsonc
git commit -m "chore: configure OpenCode project permissions"
git push
```

## 7. Что скормить модели

Выбери режим агента с доступом к редактированию и запуску инструментов; если в интерфейсе есть Build/Plan, используй Build. Вставь содержимое `START.txt` первым сообщением. Агент должен прочитать `AGENTS.md` и весь `PROMPT.md` с диска и начать реализацию.

Можно вставить целиком текст PROMPT.md в сообщение, но хранить задание в репозитории удобнее: оно не теряется вместе с короткой историей чата.

Для проверки основного сценария подготовь ссылки на свой или разрешённый для скачивания трек и плейлист SoundCloud. GTA понадобится только для отдельной проверки воспроизведения после экспорта.

Если понадобится новая сессия, отправь:

```text
Продолжай SoundCrate. Прочитай AGENTS.md, PROMPT.md, docs/STATUS.md и текущий git diff. Продолжи с первого незавершённого пункта, сохрани мои изменения. Не заменяй реальные функции заглушками. Проверяй каждый законченный этап и делай небольшие коммиты.
```

## 8. Какой результат ожидать

Основной стек — Go для логики, Wails для desktop и TypeScript для интерфейса; это не обещание буквально единственного языка во всех файлах. Скачивание обслуживается внешним yt-dlp, преобразование — FFmpeg. Проверка текущего SoundCloud-экстрактора подтверждает наличие обработки треков и плейлистов; доступность конкретного трека зависит от источника. [Исходный адаптер](https://github.com/yt-dlp/yt-dlp/blob/master/yt_dlp/extractor/soundcloud.py).

Для GTA в библиотеке есть дополнительное действие экспорта скачанной музыки. Сканирование и выбор Self Radio выполняются средствами игры; радиостанция предназначена для PC и локального воспроизведения. [Инструкция Rockstar](https://support.rockstargames.com/articles/5L6IP5RzI8kQXyXCddPO2Z/how-to-play-custom-music-on-the-self-radio-station-in-gtav-and-gta-online-on-pc).

Официальный SoundCloud API не используется как разрешение на офлайн-скачивание: его условия прямо ограничивают такую функциональность. Наличие другого технического загрузчика не отменяет прав на контент и условий источника. [Условия API](https://developers.soundcloud.com/docs/api/terms-of-use).

GitHub-репозиторий и вход в аккаунты из этого набора не создавались автоматически. После авторизации в своей среде ты получишь настоящую локальную историю и remote, а дальнейшие коммиты будет делать OpenCode по заданию.
