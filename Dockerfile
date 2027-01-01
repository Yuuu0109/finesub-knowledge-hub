FROM python:3.12-slim
ENV PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1 REVIEW_DATA_DIR=/data
WORKDIR /app/backend
COPY backend/requirements.lock backend/requirements-native.txt ./
ARG REVIEW_NATIVE=0
RUN pip install --no-cache-dir -r requirements.lock && useradd --uid 10001 --create-home review && mkdir /data && chown review:review /data
RUN if [ "$REVIEW_NATIVE" = "1" ]; then pip install --no-cache-dir -r requirements-native.txt; fi
COPY backend/ ./
USER review
EXPOSE 8765
CMD ["python", "-m", "uvicorn", "app.main:app", "--host", "0.0.0.0", "--port", "8765"]
