FROM python:3.13-alpine
RUN adduser -D -u 99 -G users hub
WORKDIR /app
COPY app/ /app/
USER hub
EXPOSE 8080
HEALTHCHECK --interval=60s --timeout=5s CMD wget -q -O - http://127.0.0.1:8080/healthz || exit 1
CMD ["python", "-u", "/app/hub.py"]
