@echo off
rem ====================================================================
rem  START.BAT - nhan dup chuot file nay de chay he thong VSF Blacklist.
rem  Moi lan chay no tu lam 4 viec:
rem    1) kiem tra Docker  2) bat Postgres + Redis + Kafka (du lieu duoc GIU NGUYEN)
rem    3) tat ban server cu neu dang chay  4) build lai code moi nhat roi chay
rem  => Sua code xong chi can chay lai file nay, khong can lam gi them.
rem ====================================================================
chcp 65001 >nul
cd /d "%~dp0"
title VSF Blacklist Server

echo.
echo [1/4] Kiem tra Docker Desktop...
docker info >nul 2>&1
if errorlevel 1 (
    echo.
    echo [LOI] Docker Desktop chua chay. Hay mo Docker Desktop, doi no san sang, roi chay lai file nay.
    pause
    exit /b 1
)

rem Khoa ma hoa du lieu (DATA_KEY, DATA_PEPPER) nam trong file rieng, KHONG commit len git.
if not exist "%~dp0.env.local.bat" (
    echo.
    echo [LOI] Thieu file .env.local.bat chua DATA_KEY va DATA_PEPPER.
    echo       Xem muc "Ma hoa du lieu" trong README.md de tao file nay.
    pause
    exit /b 1
)
call "%~dp0.env.local.bat"

rem Mat khau Kafka dev: tao ngau nhien MOT lan, luu vao .env.local.bat (khong commit).
if not defined KAFKA_SERVER_PASSWORD (
    echo Tao mat khau Kafka dev trong .env.local.bat...
    powershell -NoProfile -Command "$r=[Security.Cryptography.RandomNumberGenerator]::Create(); function New-Pw { $b=New-Object byte[] 24; $r.GetBytes($b); -join ($b | ForEach-Object { $_.ToString('x2') }) }; Add-Content -Encoding ascii -Path '%~dp0.env.local.bat' -Value @('', 'rem Mat khau Kafka dev (start.bat tu tao)', ('set KAFKA_SERVER_PASSWORD=' + (New-Pw)), ('set KAFKA_AI_PASSWORD=' + (New-Pw)))"
    call "%~dp0.env.local.bat"
)
rem Chung chi TLS dev cho Kafka (deploy\kafka\certs, khong commit).
if not exist "%~dp0deploy\kafka\certs\broker.pem" (
    go run ./cmd/devcert
    if errorlevel 1 (
        echo [LOI] Khong tao duoc chung chi TLS cho Kafka.
        pause
        exit /b 1
    )
)

echo [2/4] Bat Postgres + Redis + Kafka (du lieu duoc giu nguyen)...
rem --wait: cho Postgres qua healthcheck (pg_isready) roi moi chay tiep. Khong cho thi server co the
rem ket noi luc Postgres con "starting up" va thoat ngay (loi SQLSTATE 57P03).
docker compose -f deploy/docker-compose.yml up -d --wait --wait-timeout 180
if errorlevel 1 (
    echo.
    echo [LOI] Postgres/Redis/Kafka khong san sang sau 180 giay. Xem thong bao o tren.
    echo       Kafka: docker logs deploy-kafka-1
    pause
    exit /b 1
)

echo [3/4] Tat ban server cu (neu dang chay)...
powershell -NoProfile -Command "Get-Process | Where-Object { $_.Path -eq '%~dp0server.exe' } | Stop-Process -Force"

echo [4/4] Build lai code moi nhat...
go build -o server.exe ./cmd/server
if errorlevel 1 (
    echo.
    echo [LOI] Code dang bi loi - xem thong bao o tren. Server KHONG duoc khoi dong.
    echo       Sua loi roi chay lai file nay.
    pause
    exit /b 1
)

set APP_ENV=development
set HTTP_ADDR=127.0.0.1:8090
set DATABASE_URL=postgres://vsf:vsf@localhost:5433/vsf?sslmode=disable
set REDIS_ADDR=localhost:6379
rem Bo loc 16 bit: URL sach hau nhu khong con phai xuong DB. May dev chi co 1 server nen bat luon; he thong nhieu
rem pod phai bat theo 2 buoc (docs/RUNBOOK.md muc 17).
set FILTER_FP_BITS=16
set SESSION_SECRET=dev-secret-not-for-production-0123456789
set BOOTSTRAP_ADMIN_EMAIL=admin@example.com
set BOOTSTRAP_ADMIN_PASSWORD=ChangeMe-12345
rem Kafka: nhat ky request (bang check_requests, giu 7 ngay). AI van di qua HTTP cho toi khi dat AI_TRANSPORT=kafka
rem va AI_KAFKA_API_KEY_ID (xem README, muc Kafka).
set KAFKA_BROKERS=localhost:9092
set REQUEST_LOG_ENABLED=true
rem Kafka bat buoc dang nhap (SCRAM) + TLS. Tai khoan vsf-server chi co quyen cua server (xem deploy\kafka\start.sh).
set KAFKA_SASL_MECHANISM=SCRAM-SHA-512
set KAFKA_USERNAME=vsf-server
set KAFKA_PASSWORD=%KAFKA_SERVER_PASSWORD%
set KAFKA_TLS=true
set KAFKA_TLS_CA_FILE=%~dp0deploy\kafka\certs\ca.pem


echo.
echo =====================================================
echo   Server dang chay:  http://127.0.0.1:8090
echo   Trang quan tri:    http://127.0.0.1:8090/admin/login
echo   Tai khoan:         admin@example.com
echo   Mat khau:          ChangeMe-12345
echo -----------------------------------------------------
echo   De TAT server: nhan Ctrl+C trong cua so nay,
echo   hoac chay file stop.bat
echo =====================================================
echo.

rem Tu mo trinh duyet sau 4 giay (bo qua neu dat VSF_NO_BROWSER=1)
if not defined VSF_NO_BROWSER start "" cmd /c "timeout /t 4 /nobreak >nul & start http://127.0.0.1:8090/admin/login"

rem Dung ".\" de chay dung file trong thu muc nay (mot so may khong tu tim trong thu muc hien tai)
.\server.exe

echo.
echo Server da dung (ma thoat: %errorlevel%).
pause
