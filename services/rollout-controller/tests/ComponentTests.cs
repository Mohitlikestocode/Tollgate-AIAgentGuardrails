using Xunit;

namespace Tollgate.RolloutController.Tests;

public class ComponentTests
{
    [Fact]
    public void NameIsSet() => Assert.False(string.IsNullOrEmpty(Tollgate.RolloutController.Component.Name));
}
