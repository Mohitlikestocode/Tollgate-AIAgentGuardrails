# policy-api (C#, .NET 10). Build from the repo root:
#   docker build -f deploy/docker/policy-api.Dockerfile -t tollgate/policy-api .
FROM mcr.microsoft.com/dotnet/sdk:10.0 AS build
WORKDIR /src
COPY global.json Directory.Build.props ./
COPY services/policy-api/src services/policy-api/src
COPY services/policy-api/migrations services/policy-api/migrations
RUN dotnet publish services/policy-api/src/Tollgate.PolicyApi.csproj -c Release -o /out --no-self-contained

FROM mcr.microsoft.com/dotnet/aspnet:10.0
WORKDIR /app
COPY --from=build /out .
# The aspnet image already has a non-root user named app.
USER app
ENV ASPNETCORE_URLS=http://0.0.0.0:8080
EXPOSE 8080
ENTRYPOINT ["dotnet", "Tollgate.PolicyApi.dll"]
