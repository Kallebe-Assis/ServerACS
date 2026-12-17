@echo off
setlocal EnableDelayedExpansion
title QuasarACS - Commit e Push para o GitHub

set "REPO_DIR=%~dp0"
set "REPO_URL=https://github.com/Kallebe-Assis/ServerACS.git"
cd /d "%REPO_DIR%"

echo ============================================================
echo  QuasarACS - Commit e Push para o GitHub
echo ============================================================
echo.

REM --- 1) Verifica se estamos dentro de um repositorio git -----------------
git rev-parse --is-inside-work-tree >nul 2>&1
if errorlevel 1 (
    echo [INFO] Pasta ainda nao e um repositorio Git. Criando...
    git init -b main
    if errorlevel 1 goto :fim_erro
)
echo [OK] Repositorio Git valido: %REPO_DIR%

REM --- 2) Verifica se o remote "origin" aponta para o repo esperado --------
for /f "delims=" %%R in ('git remote get-url origin 2^>nul') do set "ORIGIN_URL=%%R"
if not defined ORIGIN_URL (
    echo [INFO] Remote "origin" nao configurado. Adicionando %REPO_URL%
    git remote add origin %REPO_URL%
    if errorlevel 1 goto :fim_erro
    set "ORIGIN_URL=%REPO_URL%"
)
echo [OK] Remote origin: %ORIGIN_URL%

echo %ORIGIN_URL% | findstr /I /C:"Kallebe-Assis/ServerACS" >nul
if errorlevel 1 (
    echo [ERRO] O remote "origin" nao aponta para %REPO_URL%
    echo Remote atual: %ORIGIN_URL%
    goto :fim_erro
)

REM --- 3) Verifica acesso/disponibilidade do repositorio remoto ------------
echo.
echo Verificando acesso ao repositorio remoto...
git ls-remote --exit-code origin >nul 2>&1
if errorlevel 1 (
    echo [ERRO] Nao foi possivel acessar o repositorio remoto.
    echo Verifique sua conexao com a internet e suas credenciais do GitHub
    echo ^(git credential manager / SSH key / token^).
    goto :fim_erro
)
echo [OK] Repositorio remoto acessivel e disponivel.

REM --- 4) Lista e conta arquivos modificados --------------------------------
echo.
echo Verificando alteracoes locais...
set /a TOTAL_ARQUIVOS=0
for /f %%C in ('git status --porcelain ^| find /c /v ""') do set "TOTAL_ARQUIVOS=%%C"

if "%TOTAL_ARQUIVOS%"=="0" (
    set /a PENDENTES=0
    for /f %%P in ('git rev-list --count @{u}..HEAD 2^>nul') do set "PENDENTES=%%P"
    if "!PENDENTES!"=="0" (
        echo [INFO] Nenhuma alteracao para enviar. Repositorio ja esta atualizado.
        goto :fim_ok
    )
    echo [INFO] Nenhum arquivo alterado, mas ha !PENDENTES! commit^(s^) local^(is^) ainda nao enviado^(s^).
    goto :push
)

echo [OK] %TOTAL_ARQUIVOS% arquivo(s) alterado(s):
git status --porcelain
echo.

REM --- 4b) Seguranca: .env e os pacotes gerados ^(release\^) NUNCA vao para o GitHub
git check-ignore -q .env
if errorlevel 1 (
    echo [ERRO] O arquivo .env nao esta no .gitignore.
    goto :fim_erro
)
git check-ignore -q release/x.tar.gz
if errorlevel 1 (
    echo [ERRO] A pasta release\ nao esta no .gitignore ^(pacotes gerados^).
    goto :fim_erro
)

REM --- 5) Monta a mensagem de commit ----------------------------------------
set "DATA_HORA=%date% %time%"
set "MSG=Atualizacao automatica - %DATA_HORA%"
set /p "MSG_INPUT=Mensagem do commit [ENTER para usar "%MSG%"]: "
if not "%MSG_INPUT%"=="" set "MSG=%MSG_INPUT%"

REM --- 6) git add ------------------------------------------------------------
echo.
echo Adicionando arquivos...
git add -A
if errorlevel 1 (
    echo [ERRO] Falha ao executar "git add -A".
    goto :fim_erro
)

REM --- 7) git commit ----------------------------------------------------------
echo Criando commit...
git commit -m "%MSG%"
if errorlevel 1 (
    echo [ERRO] Falha ao criar o commit.
    goto :fim_erro
)

:push
REM --- 8) git push -------------------------------------------------------------
for /f "delims=" %%B in ('git rev-parse --abbrev-ref HEAD') do set "BRANCH=%%B"
echo.
echo Enviando para o GitHub ^(branch: %BRANCH%^)...
git push -u origin %BRANCH%
if errorlevel 1 (
    echo [ERRO] Falha ao enviar as alteracoes para o GitHub.
    goto :fim_erro
)

echo.
echo ============================================================
echo  [OK] Push concluido com sucesso!
echo  Branch: %BRANCH%
echo  Arquivos enviados: %TOTAL_ARQUIVOS%
echo  Repositorio: %REPO_URL%
echo  O GitHub Actions gera o pacote ^(Release build-commit^) em 2 a 3 minutos.
echo ============================================================
goto :fim_ok

:fim_erro
echo.
echo ============================================================
echo  Operacao interrompida devido a um erro acima.
echo ============================================================
pause
exit /b 1

:fim_ok
pause
exit /b 0
