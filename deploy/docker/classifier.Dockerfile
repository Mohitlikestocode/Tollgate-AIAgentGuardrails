# The prompt injection classifier. The model is trained while the image is built, from the seeded synthetic data
# (see docs/classifier.md for what that does and does not mean). Build from the repository root:
#   docker build -f deploy/docker/classifier.Dockerfile -t tollgate/classifier .
FROM python:3.12-slim AS build
WORKDIR /src
COPY services/classifier/requirements-train.txt .
RUN pip install --no-cache-dir -r requirements-train.txt
COPY services/classifier/tollgate_classifier tollgate_classifier
RUN python -m tollgate_classifier.train --out /models --version v1 > /dev/null

FROM python:3.12-slim
WORKDIR /app
COPY services/classifier/requirements-serve.txt .
RUN pip install --no-cache-dir -r requirements-serve.txt
COPY services/classifier/tollgate_classifier tollgate_classifier
COPY --from=build /models /models
USER 10001:10001
EXPOSE 8090
CMD ["python", "-m", "tollgate_classifier.serve", "--models", "/models", "--listen", "0.0.0.0:8090"]
