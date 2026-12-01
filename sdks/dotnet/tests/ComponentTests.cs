using Xunit;

namespace Tollgate.Sdk.Tests;

public class ComponentTests
{
    [Fact]
    public void NameIsSet() => Assert.False(string.IsNullOrEmpty(Tollgate.Sdk.Component.Name));
}
