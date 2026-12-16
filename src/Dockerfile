FROM python:3-alpine

WORKDIR /app

RUN pip install --no-cache-dir fastapi uvicorn

COPY main.py .

CMD ["python", "-m", "uvicorn", "main:app", "--host", "0.0.0.0", "--port", "8080"]
