FROM docker.io/library/python:3.12-alpine
COPY server.py /app/server.py
USER 65534:65534
EXPOSE 8080
CMD ["python", "-u", "/app/server.py"]
