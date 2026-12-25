# Ascent Bases

Controle das bases do Ascent (arquivos `.FDB`, Firebird) entre os PCs dos técnicos, com a VPS como lugar central.

- **servidor/**: serviço na VPS (FastAPI, Docker), atrás do Traefik em `https://srv2288703.hstgr.cloud/ascent/`.
- **programa/**: programa do Windows (Go, um único `.exe`) com a janela de bases, login e atualização automática.

## Como funciona

- Cada técnico entra com usuário e senha. O administrador cria, renomeia, redefine senha e desativa técnicos.
- **Baixar** traz a base para `Documentos\BASES` e registra quem está com ela (mais de um técnico pode estar).
- **Devolver** só com o Ascent fechado: confere a assinatura (SHA-256), guarda a versão anterior (10 por base) e apaga a cópia local.
- Se a base mudou na VPS depois da retirada, a devolução vira **conflito**: a cópia é guardada à parte, nada é sobrescrito.
- **Apagar** (só administrador) move a base para a lixeira da VPS.
- Tudo vai para o **histórico** (`/data/log.jsonl`).

## Lançar uma versão nova do programa

Mude o número em `programa/VERSAO` (ex.: `1.2.3`), anote a mudança em `VERSOES.md` e envie para a `main`.

O GitHub Actions (`.github/workflows/versao.yml`) roda os testes, compila o `AscentBases.exe`, cria a Release com o instalador e publica o programa na VPS. Os PCs mostram **"Nova versão disponível — Atualizar agora"**, baixam pela VPS, conferem a assinatura e reiniciam sozinhos.

Precisa do segredo **`UPDATE_KEY`** no repositório (Settings → Secrets and variables → Actions), com o mesmo valor da variável `UPDATE_KEY` do projeto `ascent-bases` na VPS.

## Atualizar o servidor

```
python servidor/gerar_compose.py > docker-compose.yml
```

Cole o resultado no projeto `ascent-bases` do Docker Manager (hPanel) com as variáveis `SETUP_CODE` e `UPDATE_KEY`. Os dados ficam em `/docker/ascent-bases/data` e não são apagados.

## Testes

```
pip install "fastapi==0.115.*" httpx
python servidor/teste_servidor.py
cd programa && go vet ./...
```

## Dados na VPS (`/docker/ascent-bases/data`)

| Pasta/arquivo | Conteúdo |
|---|---|
| `bases/` | versão atual de cada base |
| `versoes/` | 10 versões anteriores de cada base |
| `conflitos/` | devoluções que deram conflito |
| `lixeira/` | bases apagadas |
| `atualizacao/` | última versão publicada do programa |
| `usuarios.json`, `sessoes.json` | logins (senhas com PBKDF2) |
| `estado.json` | versão e quem está com cada base |
| `log.jsonl` | histórico |
