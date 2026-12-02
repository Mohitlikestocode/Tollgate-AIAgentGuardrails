# The Change Insights ranker. It is trained on the fault-injection lab while the image is built (see docs/change-insights.md).
# Build from the repository root:
#   docker build -f deploy/docker/ranker.Dockerfile -t tollgate/ranker .
FROM python:3.12-slim
WORKDIR /app
# LightGBM needs the OpenMP runtime, which the slim image leaves out.
RUN apt-get update && apt-get install -y --no-install-recommends libgomp1 && rm -rf /var/lib/apt/lists/*
COPY services/insights-ranker/requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY services/insights-ranker/tollgate_ranker tollgate_ranker
RUN python -m tollgate_ranker.rank --out /models > /dev/null
USER 10001:10001
EXPOSE 8095
CMD ["python", "-m", "tollgate_ranker.serve", "--model", "/models/ranker.txt", "--listen", "0.0.0.0:8095"]
